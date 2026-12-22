package main

// ミスの内訳と set の偏りの解析（-breakdown-json、#124）。
//
// VPLC（UnifiedCache）の entry（長さと network）を key にして、同じ packet 列で次を数える。
//   - 挿入されない packet（exclusive で leaf にならない）: どの cache でも必ずミスする
//   - 初回参照: その key を初めて見た packet
//   - 同じ entry 数の fully associative LRU のミス（初回参照と挿入されない packet を含む）
// cache 側のミスからこれを引いたものが、set への割り当てによるミス（衝突と、同じ entry が複数の set に入る重複）になる。
//
// 各 PS の構成（index の付け方）については、-breakdown-window packet ごとに、使われた key を set に割り当てて数え、
// 次の値を window で平均する。
//   - dup: 使われた (set, key) の数 / key の数。短いプレフィクスが複数の set に入ると 1 を超える
//   - dispersion: set ごとの entry 数の分散 / 平均。一様な hash（Poisson）なら 1、偏るほど大きい
//   - overflow: way を超えて入りきらない entry の割合（Σ max(0, n − way) / Σ n）
//   - max_over_mean: 最も多い set の entry 数 / 平均

import (
	"container/list"
	"encoding/json"
	"fmt"
	"os"

	"test-module/cache"
)

// faLRU は key の fully associative LRU。
type faLRU struct {
	capacity int
	order    *list.List
	items    map[uint64]*list.Element
}

func newFALRU(capacity int) *faLRU {
	return &faLRU{capacity: capacity, order: list.New(), items: make(map[uint64]*list.Element, capacity)}
}

// access は hit なら true。ミスなら key を入れ、あふれたら最も古い key を追い出す。
func (c *faLRU) access(key uint64) bool {
	if e, ok := c.items[key]; ok {
		c.order.MoveToFront(e)
		return true
	}
	c.items[key] = c.order.PushFront(key)
	if c.order.Len() > c.capacity {
		old := c.order.Back()
		c.order.Remove(old)
		delete(c.items, old.Value.(uint64))
	}
	return false
}

func entryKey(length int8, network uint32) uint64 {
	return uint64(uint8(length))<<32 | uint64(network)
}

type setLoadObserver struct {
	configID       string
	cacheIndexType int
	unified        *cache.UnifiedCache
	sets           int
	way            int
	pairs          map[uint64]struct{} // window の中の (set, key)
	windows        uint64
	sumDup         float64
	sumDispersion  float64
	sumOverflow    float64
	sumMaxOverMean float64
}

type breakdownState struct {
	path      string
	window    uint64
	capacity  int
	way       int
	keySource *cache.UnifiedCache
	fa        *faLRU
	seen      map[uint64]struct{}
	winKeys   map[uint64]struct{}
	winPkts   uint64
	packets   uint64
	rejected  uint64
	firstRefs uint64
	faMisses  uint64
	observers []*setLoadObserver
	// #163（-match-breakdown）
	cur      packetInfo
	matchObs []*matchObserver
	joint    *jointCounter // -match-joint（#171）
}

// newBreakdown は warm の PS の構成から解析の状態を作る。PS の構成が無いときはエラー。
func newBreakdown(opts options, runs []runState) (*breakdownState, error) {
	b := &breakdownState{
		path: opts.breakdownJSON, window: opts.breakdownWindow, capacity: opts.psCapacity, way: opts.way,
		fa: newFALRU(opts.psCapacity), seen: make(map[uint64]struct{}), winKeys: make(map[uint64]struct{}),
	}
	for i := range runs {
		uc, ok := runs[i].sim.Cache.(*cache.UnifiedCache)
		if !ok {
			continue
		}
		if b.keySource == nil {
			b.keySource = uc
		}
		indexType, err := parseIntList(runs[i].config.cacheIndexType)
		if err != nil || len(indexType) != 1 {
			return nil, fmt.Errorf("cache index type of %s: %q", runs[i].config.id, runs[i].config.cacheIndexType)
		}
		b.observers = append(b.observers, &setLoadObserver{
			configID: runs[i].config.id, cacheIndexType: indexType[0], unified: uc,
			sets: uc.SetCount(), way: runs[i].config.way, pairs: make(map[uint64]struct{}),
		})
		if opts.matchBreakdown {
			if uc.InsertionPolicy != cache.UnifiedCacheInsertionPolicyExclusive {
				return nil, fmt.Errorf("-match-breakdown は exclusive の構成だけ: %s", runs[i].config.id)
			}
			o := &matchObserver{
				runIndex: i, configID: runs[i].config.id, cacheIndexType: indexType[0], l: matchIndexL(indexType[0]), unified: uc,
				inSet: make(map[uint64]struct{}), copies: make(map[uint64]int32), lastCause: make(map[uint64]int8), insertSet: -1,
			}
			uc.InsertObserver = o.onInsert
			b.matchObs = append(b.matchObs, o)
		}
	}
	if opts.matchJoint {
		var types []int
		for _, o := range b.observers {
			types = append(types, o.cacheIndexType)
		}
		if len(runs) != len(types) {
			return nil, fmt.Errorf("-match-joint は PS（UnifiedCache）の構成だけで使う")
		}
		j, err := newJointCounter(types)
		if err != nil {
			return nil, err
		}
		b.joint = j
	}
	if b.keySource == nil {
		return nil, fmt.Errorf("-breakdown-json には PS（UnifiedCache）の構成が要る")
	}
	return b, nil
}

func (b *breakdownState) observe(packet *cache.MinPacket) {
	b.packets++
	f := packet.FiveTuple()
	length, network, ok := b.keySource.EntryKey(f)
	b.cur = packetInfo{length: length, ok: ok}
	if !ok {
		b.rejected++
		b.faMisses++
	} else {
		key := entryKey(length, network)
		b.cur.key = key
		if _, seen := b.seen[key]; !seen {
			b.seen[key] = struct{}{}
			b.firstRefs++
		} else {
			b.cur.wasSeen = true
		}
		if b.fa.access(key) {
			b.cur.faHit = true
		} else {
			b.faMisses++
		}
		b.winKeys[key] = struct{}{}
		for _, o := range b.observers {
			set := o.unified.PlacementSet(f, length)
			o.pairs[uint64(set)<<37|key] = struct{}{}
		}
	}
	b.winPkts++
	if b.winPkts == b.window {
		b.closeWindow()
	}
}

// afterPacket は packet をすべての構成に流した後に呼ぶ（-match-breakdown）。
func (b *breakdownState) afterPacket(runs []runState) {
	for _, o := range b.matchObs {
		o.after(runs[o.runIndex].lastHit, &b.cur)
	}
	if b.joint != nil {
		b.joint.after(runs, &b.cur)
	}
}

func (b *breakdownState) closeWindow() {
	if len(b.winKeys) > 0 {
		for _, o := range b.observers {
			o.close(len(b.winKeys))
		}
	}
	b.winKeys = make(map[uint64]struct{})
	b.winPkts = 0
}

func (o *setLoadObserver) close(keys int) {
	counts := make([]int, o.sets)
	for pair := range o.pairs {
		counts[pair>>37]++
	}
	n := float64(len(o.pairs))
	mean := n / float64(o.sets)
	var sq, over float64
	most := 0
	for _, c := range counts {
		d := float64(c) - mean
		sq += d * d
		if c > o.way {
			over += float64(c - o.way)
		}
		if c > most {
			most = c
		}
	}
	o.windows++
	o.sumDup += n / float64(keys)
	o.sumDispersion += (sq / float64(o.sets)) / mean
	o.sumOverflow += over / n
	o.sumMaxOverMean += float64(most) / mean
	o.pairs = make(map[uint64]struct{})
}

type breakdownObserverJSON struct {
	ConfigID       string  `json:"config_id"`
	CacheIndexType int     `json:"cache_index_type"`
	Sets           int     `json:"sets"`
	Windows        uint64  `json:"windows"`
	Dup            float64 `json:"dup"`
	Dispersion     float64 `json:"dispersion"`
	Overflow       float64 `json:"overflow"`
	MaxOverMean    float64 `json:"max_over_mean"`
}

type breakdownJSON struct {
	Trace           string                  `json:"trace_path"`
	Rule            string                  `json:"rule_path"`
	Capacity        int                     `json:"capacity"`
	Way             int                     `json:"way"`
	Window          uint64                  `json:"window"`
	Packets         uint64                  `json:"packets"`
	Rejected        uint64                  `json:"rejected"`
	FirstReferences uint64                  `json:"first_references"`
	DistinctKeys    int                     `json:"distinct_keys"`
	FAMisses        uint64                  `json:"fa_lru_misses"`
	Observers       []breakdownObserverJSON `json:"observers"`
	MatchObservers  []matchObserverJSON     `json:"match_observers,omitempty"`
	SetHash         string                  `json:"set_hash,omitempty"`
	Joint           []jointCountJSON        `json:"joint,omitempty"`
}

// write は最後の途中の window を捨てて（packet 数が window に満たないため）JSON を書く。
func (b *breakdownState) write(opts options) error {
	out := breakdownJSON{
		Trace: opts.trace, Rule: opts.ruleFile, Capacity: b.capacity, Way: b.way, Window: b.window,
		Packets: b.packets, Rejected: b.rejected, FirstReferences: b.firstRefs, DistinctKeys: len(b.seen),
		FAMisses: b.faMisses,
	}
	for _, o := range b.observers {
		w := float64(o.windows)
		if o.windows == 0 {
			w = 1
		}
		out.Observers = append(out.Observers, breakdownObserverJSON{
			ConfigID: o.configID, CacheIndexType: o.cacheIndexType, Sets: o.sets, Windows: o.windows,
			Dup: o.sumDup / w, Dispersion: o.sumDispersion / w, Overflow: o.sumOverflow / w, MaxOverMean: o.sumMaxOverMean / w,
		})
	}
	if b.joint != nil {
		out.SetHash, out.Joint = opts.setHash, b.joint.json()
	}
	for _, o := range b.matchObs {
		out.MatchObservers = append(out.MatchObservers, o.json())
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(b.path, data, 0o644)
}

// ---------------------------------------------------------------- #163: 構成ごとのミスの分類と追い出しの原因

// -match-breakdown を付けると、PS の各構成について VPC のミスを次に分ける（-breakdown-json に書く）。
//   - uncached:  挿入されない packet（/25 以上・route なし）
//   - first:     その entry を trace の中で初めて見た
//   - dup_first: entry は前に見たが、この set には入ったことがない（重複格納で直接増えるミス。p < L でだけ起きる）
//   - conflict:  上以外で、同じ entry 数の fully associative LRU ならこの packet は hit する
//   - capacity:  上以外で、FA LRU でもミスする
// さらに entry の長さ p と構成の L の大小で lt（p < L）・eq・gt・na（挿入されない）に分ける。
//
// conflict・capacity のミスは、その entry がこの set から最後に追い出されたときの原因でも分ける。追い出した直後の
// set（入った entry と、追い出された entry より新しい way-1 個）と追い出された entry を見て
//   - conc（set 集中）: p >= L の entry のうち、上位 L bit が同じ別の entry がある（追い出された entry を含めて数える）
//   - dup（重複格納）:  p < L の entry で、同じ entry の copy がキャッシュの別の set にもあるものがある
//   - both / none
// 追い出された entry は LRU なので set の他の entry はすべてそれより新しく、conc・dup に当たる entry が
// set に無ければその時点では追い出されなかった、という意味での原因。L の無い構成（Oracle など）では数えない。

var matchGroups = []string{"lt", "eq", "gt", "na"}
var matchCategories = []string{"uncached", "first", "dup_first", "conflict", "capacity"}
var matchCauses = []string{"none", "conc", "dup", "both"}

type matchObserver struct {
	runIndex       int
	configID       string
	cacheIndexType int
	l              int // 0 なら L の無い構成
	unified        *cache.UnifiedCache
	inSet          map[uint64]struct{} // (set, key) で一度でも入ったもの
	copies         map[uint64]int32    // key ごとのキャッシュ内の copy の数
	lastCause      map[uint64]int8     // (set, key) を最後に追い出したときの原因
	insertSet      int64               // この packet で入れた set（入れていなければ -1）
	hits           uint64
	misses         [4][5]uint64
	causeMisses    [4][2][4]uint64 // [group][conflict, capacity][cause]
	evictions      [4]uint64
}

// matchIndexL は構成の L（direct は 100+L、#163 の index は DecodeMatchIndexType）。L が無ければ 0。
func matchIndexL(t int) int {
	if t > cache.CACHE_INDEX_TYPE_PREFIX_DIRECT_BASE && t <= cache.CACHE_INDEX_TYPE_PREFIX_DIRECT_BASE+32 {
		return t - cache.CACHE_INDEX_TYPE_PREFIX_DIRECT_BASE
	}
	if _, l, _, ok := cache.DecodeMatchIndexType(t); ok {
		return l
	}
	return 0
}

func ukey(k cache.UnifiedEntryKey) uint64 { return entryKey(int8(k.Length), k.Network) }

func setKey(set uint, key uint64) uint64 { return uint64(set)<<37 | key }

func (o *matchObserver) onInsert(set uint, inserted, victim cache.UnifiedEntryKey, hasVictim bool) {
	if o.insertSet >= 0 {
		panic("1 packet で 2 回挿入した（exclusive でない？）")
	}
	o.insertSet = int64(set)
	o.copies[ukey(inserted)]++
	if !hasVictim {
		return
	}
	vk := ukey(victim)
	if o.copies[vk]--; o.copies[vk] <= 0 {
		delete(o.copies, vk)
	}
	if o.l == 0 {
		return
	}
	c := o.evictCause(o.unified.Sets[set].ResidentKeys(), victim)
	o.lastCause[setKey(set, vk)] = int8(c)
	o.evictions[c]++
}

// evictCause は追い出した直後の set の entry と追い出された entry から原因を決める。
func (o *matchObserver) evictCause(resident []cache.UnifiedEntryKey, victim cache.UnifiedEntryKey) int {
	l := o.l
	conc, dup := false, false
	tops := make(map[uint32]struct{}, len(resident)+1)
	add := func(k cache.UnifiedEntryKey) {
		p := int(k.Length)
		if p < l {
			return
		}
		top := k.Network >> (p - l)
		if _, ok := tops[top]; ok {
			conc = true
		}
		tops[top] = struct{}{}
	}
	add(victim)
	for _, k := range resident {
		add(k)
		if int(k.Length) < l && o.copies[ukey(k)] >= 2 {
			dup = true
		}
	}
	switch {
	case conc && dup:
		return 3
	case dup:
		return 2
	case conc:
		return 1
	}
	return 0
}

func (o *matchObserver) group(length int8, ok bool) int {
	switch {
	case !ok:
		return 3
	case o.l == 0 || int(length) == o.l:
		return 1
	case int(length) < o.l:
		return 0
	}
	return 2
}

// after は 1 packet をすべての構成に流した後に呼ぶ。cur は breakdownState.observe で決めた packet の情報。
func (o *matchObserver) after(hit bool, cur *packetInfo) {
	defer func() { o.insertSet = -1 }()
	if hit {
		if o.insertSet >= 0 {
			panic("hit なのに挿入した")
		}
		o.hits++
		return
	}
	g := o.group(cur.length, cur.ok)
	if !cur.ok {
		if o.insertSet >= 0 {
			panic("挿入しない packet を挿入した")
		}
		o.misses[g][0]++
		return
	}
	if o.insertSet < 0 {
		panic("ミスしたのに挿入していない")
	}
	set := uint(o.insertSet)
	sk := setKey(set, cur.key)
	_, wasInSet := o.inSet[sk]
	var c int
	switch {
	case !cur.wasSeen:
		c = 1
	case !wasInSet:
		c = 2
	case cur.faHit:
		c = 3
	default:
		c = 4
	}
	o.misses[g][c]++
	if (c == 3 || c == 4) && o.l > 0 {
		cause, ok := o.lastCause[sk]
		if !ok {
			panic("追い出しの記録が無い conflict/capacity ミス")
		}
		o.causeMisses[g][c-3][cause]++
	}
	o.inSet[sk] = struct{}{}
}

// packetInfo は breakdownState.observe で決めた、今の packet の entry の情報。
type packetInfo struct {
	key     uint64
	length  int8
	ok      bool
	wasSeen bool
	faHit   bool
}

type matchObserverJSON struct {
	ConfigID       string                                  `json:"config_id"`
	CacheIndexType int                                     `json:"cache_index_type"`
	L              int                                     `json:"l"`
	Hits           uint64                                  `json:"hits"`
	Misses         map[string]map[string]uint64            `json:"misses"`       // [group][category]
	CauseMisses    map[string]map[string]map[string]uint64 `json:"cause_misses"` // [group][conflict|capacity][cause]
	Evictions      map[string]uint64                       `json:"evictions"`    // [cause]
}

func (o *matchObserver) json() matchObserverJSON {
	j := matchObserverJSON{
		ConfigID: o.configID, CacheIndexType: o.cacheIndexType, L: o.l, Hits: o.hits,
		Misses: map[string]map[string]uint64{}, CauseMisses: map[string]map[string]map[string]uint64{}, Evictions: map[string]uint64{},
	}
	for g, gn := range matchGroups {
		j.Misses[gn] = map[string]uint64{}
		for c, cn := range matchCategories {
			j.Misses[gn][cn] = o.misses[g][c]
		}
		j.CauseMisses[gn] = map[string]map[string]uint64{}
		for c, cn := range []string{"conflict", "capacity"} {
			j.CauseMisses[gn][cn] = map[string]uint64{}
			for k, kn := range matchCauses {
				j.CauseMisses[gn][cn][kn] = o.causeMisses[g][c][k]
			}
		}
	}
	for k, kn := range matchCauses {
		j.Evictions[kn] = o.evictions[k]
	}
	return j
}
