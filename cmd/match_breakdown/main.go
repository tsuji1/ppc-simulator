// match_breakdown は、VPC（Variable Prefix-Length Cache）のオーバーマッチ・アンダーマッチが
// ミスをどれだけ増やしているかを測る（research-routing-table-cache #163）。
//
// キャッシュの動作は cmd/variable_index_explore の static と同じ（direct index = 上位 L bit の下位
// log2(set 数) bit、way 内 LRU、set 内 LPM、entry は leaf の prefix で /9 未満は /9、/25 以上と route なしは入れない）。
// その上で、set を選ぶ長さだけを変えた次の構成を比べる。p は packet の leaf から決まる entry の長さ（オラクル）。
//
//   - vpc:      L（先頭 -train packet で /9〜/24 からミス最小の L を選ぶ。本番の評価と同じ）
//   - no-over:  min(p, L)。オーバーマッチ（p < L で同じ entry が複数 set に入る）を消す
//   - no-under: max(p, L)。アンダーマッチ（p > L で異なる entry が 1 set に集まる）を消す
//   - ideal:    p（CacheIndexType=50 の ideal-entry と同じ）。両方を消す
//   - fa:       同じ entry 数の fully associative LRU
//
// ミスは次に分け、さらに entry の長さ p と L の大小（lt / eq / gt、入れない packet は na）で分ける。
//
//   - first:     leaf が初めて出てきた（どの構成でも避けられない）
//   - uncached:  /25 以上・route なし（入れない）
//   - dup_first: leaf は前に出てきたが、この set に入ったことがない（重複による初回ミス）
//   - conflict:  上以外で、FA LRU なら hit する
//   - capacity:  上以外で、FA LRU でもミスする
package main

import (
	"bufio"
	"encoding/binary"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const (
	minTagLen = 9
	maxTagLen = 24
)

// ---------------------------------------------------------------- trace

type trace struct {
	dst  []uint32
	clen []int8 // 挿入する entry の長さ（9..24）。入れない packet は -1
}

func (t *trace) append(dst uint32, leaf int) {
	cl := int8(-1)
	if leaf >= 0 && leaf <= maxTagLen {
		cl = int8(max(leaf, minTagLen))
	}
	t.dst = append(t.dst, dst)
	t.clen = append(t.clen, cl)
}

// readDstLeaf は export_dst_leaf / index_probe_explore の .dstleaf（5 byte/packet: DstIP LE uint32、leaf 長 int8）を読む。
func readDstLeaf(r io.Reader, maxPackets int) *trace {
	t := &trace{}
	br := bufio.NewReaderSize(r, 1<<22)
	var buf [5]byte
	for n := 0; maxPackets <= 0 || n < maxPackets; n++ {
		if _, err := io.ReadFull(br, buf[:]); err != nil {
			break
		}
		t.append(binary.LittleEndian.Uint32(buf[:4]), int(int8(buf[4])))
	}
	return t
}

// ---------------------------------------------------------------- set-associative LRU

func makeKey(dst uint32, l int) uint64 { return uint64(dst>>(32-l))<<8 | uint64(l) }

func log2Int(n int) int {
	k := 0
	for 1<<k < n {
		k++
	}
	return k
}

// indexOf は direct index（上位 l bit の prefix の下位 log2(nsets) bit）。
func indexOf(dst uint32, l, nsets int) int { return int(uint64(dst)>>(32-l)) & (nsets - 1) }

// setArray は variable_index_explore と同じ。tag は key（0 は invalid）、位置 0 が MRU。
type setArray struct {
	way, nsets int
	tags       []uint64
}

func newSetArray(nsets, way int) *setArray {
	return &setArray{way: way, nsets: nsets, tags: make([]uint64, nsets*way)}
}

func (a *setArray) lookup(set int, dst uint32) int {
	base := set * a.way
	best, bestLen := -1, 0
	for i := 0; i < a.way; i++ {
		k := a.tags[base+i]
		if k == 0 {
			continue
		}
		l := int(k & 0xff)
		if l > bestLen && uint64(dst>>(32-l)) == k>>8 {
			best, bestLen = i, l
		}
	}
	return best
}

func (a *setArray) access(set int, dst uint32, clen int8) bool {
	base := set * a.way
	if pos := a.lookup(set, dst); pos >= 0 {
		k := a.tags[base+pos]
		copy(a.tags[base+1:base+pos+1], a.tags[base:base+pos])
		a.tags[base] = k
		return true
	}
	if clen > 0 {
		copy(a.tags[base+1:base+a.way], a.tags[base:base+a.way-1])
		a.tags[base] = makeKey(dst, int(clen))
	}
	return false
}

// ---------------------------------------------------------------- fully associative LRU

// faLRU は key（leaf prefix）の LRU。入る leaf は互いに入れ子にならないので、完全一致で LPM と同じになる。
type faLRU struct {
	cap        int
	pos        map[uint64]int32
	keys       []uint64
	prev, next []int32
	head, tail int32 // head が MRU
}

func newFA(capacity int) *faLRU {
	return &faLRU{cap: capacity, pos: make(map[uint64]int32, capacity), head: -1, tail: -1}
}

func (f *faLRU) unlink(i int32) {
	if f.prev[i] >= 0 {
		f.next[f.prev[i]] = f.next[i]
	} else {
		f.head = f.next[i]
	}
	if f.next[i] >= 0 {
		f.prev[f.next[i]] = f.prev[i]
	} else {
		f.tail = f.prev[i]
	}
}

func (f *faLRU) pushFront(i int32) {
	f.prev[i], f.next[i] = -1, f.head
	if f.head >= 0 {
		f.prev[f.head] = i
	}
	f.head = i
	if f.tail < 0 {
		f.tail = i
	}
}

// access は hit したかを返し、ミスなら key を入れる（key が 0 なら入れない）。
func (f *faLRU) access(key uint64) bool {
	if key == 0 {
		return false
	}
	if i, ok := f.pos[key]; ok {
		f.unlink(i)
		f.pushFront(i)
		return true
	}
	var i int32
	if len(f.keys) < f.cap {
		i = int32(len(f.keys))
		f.keys = append(f.keys, key)
		f.prev = append(f.prev, -1)
		f.next = append(f.next, -1)
	} else {
		i = f.tail
		delete(f.pos, f.keys[i])
		f.unlink(i)
		f.keys[i] = key
	}
	f.pos[key] = i
	f.pushFront(i)
	return false
}

// faHits は trace 全体を FA LRU に流し、packet ごとの hit を返す。
func faHits(t *trace, capacity int) []bool {
	f := newFA(capacity)
	hit := make([]bool, len(t.dst))
	for i, dst := range t.dst {
		var key uint64
		if t.clen[i] > 0 {
			key = makeKey(dst, int(t.clen[i]))
		}
		hit[i] = f.access(key)
	}
	return hit
}

// ---------------------------------------------------------------- 構成

var variants = []string{"vpc", "no-over", "no-under", "ideal"}

// indexLen は構成ごとの set を選ぶ長さ。入れない packet（clen < 0）は L で引く。
func indexLen(variant string, l int, clen int8) int {
	p := int(clen)
	if p <= 0 {
		return l
	}
	switch variant {
	case "vpc":
		return l
	case "no-over":
		return min(p, l)
	case "no-under":
		return max(p, l)
	case "ideal":
		return p
	}
	panic("unknown variant " + variant)
}

// staticHits は index 長 L 固定で [0, n) を流した hit 数。
func staticHits(t *trace, n, capacity, way, l int) uint64 {
	nsets := capacity / way
	a := newSetArray(nsets, way)
	var hits uint64
	for i := 0; i < n; i++ {
		if a.access(indexOf(t.dst[i], l, nsets), t.dst[i], t.clen[i]) {
			hits++
		}
	}
	return hits
}

// chooseL は先頭 train packet でミスが最小の L（/9〜/24、同数なら短い L）を返す。
func chooseL(t *trace, train, capacity, way int) (int, map[int]uint64) {
	n := min(train, len(t.dst))
	hits := map[int]uint64{}
	best, bestHits := 0, uint64(0)
	for l := minTagLen; l <= maxTagLen; l++ {
		h := staticHits(t, n, capacity, way, l)
		hits[l] = h
		if best == 0 || h > bestHits {
			best, bestHits = l, h
		}
	}
	return best, hits
}

var groups = []string{"lt", "eq", "gt", "na"}
var categories = []string{"first", "uncached", "dup_first", "conflict", "capacity"}

func groupOf(clen int8, l int) int {
	switch {
	case clen <= 0:
		return 3
	case int(clen) < l:
		return 0
	case int(clen) == l:
		return 1
	default:
		return 2
	}
}

type result struct {
	Trace, Variant      string
	Capacity, Way, L    int
	Packets, Hits       uint64
	Miss                [4][5]uint64 // [group][category]
	DupShare            float64      // キャッシュ内で同じ leaf の 2 個目以降の copy が占める割合（sample の平均）
	OverflowShare       float64      // window 内で異なる leaf が way 数を超えた set へのアクセスの割合
	OverflowShareCached float64      // 上を入れる packet だけで数えたもの
}

// run は 1 構成を流してミスを分ける。faHit は同じ entry 数の FA LRU の packet ごとの hit。
func run(t *trace, capacity, way, l int, variant string, faHit []bool, sampleEvery, window int) *result {
	nsets := capacity / way
	a := newSetArray(nsets, way)
	res := &result{Variant: variant, Capacity: capacity, Way: way, L: l, Packets: uint64(len(t.dst))}
	seen := map[uint64]struct{}{}       // 一度でも出てきた leaf
	inSet := map[uint64]struct{}{}      // (leaf, set) の組で、入ったことがあるもの
	winKeys := map[uint64]struct{}{}    // window 内の (set, leaf)
	winDistinct := make([]int32, nsets) // window 内で set に来た異なる leaf の数
	winAccess := make([]int64, nsets)
	winCached := make([]int64, nsets)
	var ovAll, ovCached, allAcc, cachedAcc int64
	var dupSum float64
	var dupN int
	flushWindow := func() {
		for s := 0; s < nsets; s++ {
			if int(winDistinct[s]) > way {
				ovAll += winAccess[s]
				ovCached += winCached[s]
			}
			allAcc += winAccess[s]
			cachedAcc += winCached[s]
			winDistinct[s], winAccess[s], winCached[s] = 0, 0, 0
		}
		clear(winKeys)
	}
	for i, dst := range t.dst {
		cl := t.clen[i]
		s := indexOf(dst, indexLen(variant, l, cl), nsets)
		winAccess[s]++
		var key uint64
		if cl > 0 {
			key = makeKey(dst, int(cl))
			winCached[s]++
			wk := key<<16 | uint64(s)
			if _, ok := winKeys[wk]; !ok {
				winKeys[wk] = struct{}{}
				winDistinct[s]++
			}
		}
		if a.access(s, dst, cl) {
			res.Hits++
		} else {
			g := groupOf(cl, l)
			var c int
			switch {
			case cl <= 0:
				c = 1
			default:
				_, wasSeen := seen[key]
				_, wasInSet := inSet[key<<16|uint64(s)]
				switch {
				case !wasSeen:
					c = 0
				case !wasInSet:
					c = 2
				case faHit[i]:
					c = 3
				default:
					c = 4
				}
			}
			res.Miss[g][c]++
			if cl > 0 {
				inSet[key<<16|uint64(s)] = struct{}{}
			}
		}
		if cl > 0 {
			seen[key] = struct{}{}
		}
		if window > 0 && (i+1)%window == 0 {
			flushWindow()
		}
		if sampleEvery > 0 && (i+1)%sampleEvery == 0 {
			dupSum += dupShare(a)
			dupN++
		}
	}
	if window > 0 {
		flushWindow()
	}
	if dupN > 0 {
		res.DupShare = dupSum / float64(dupN)
	}
	if allAcc > 0 {
		res.OverflowShare = float64(ovAll) / float64(allAcc)
	}
	if cachedAcc > 0 {
		res.OverflowShareCached = float64(ovCached) / float64(cachedAcc)
	}
	return res
}

// dupShare はキャッシュ内の有効な entry のうち、同じ leaf の 2 個目以降の copy の割合。
func dupShare(a *setArray) float64 {
	distinct := map[uint64]struct{}{}
	valid := 0
	for _, k := range a.tags {
		if k != 0 {
			valid++
			distinct[k] = struct{}{}
		}
	}
	if valid == 0 {
		return 0
	}
	return float64(valid-len(distinct)) / float64(valid)
}

// faResult は FA LRU のミスを同じ分け方（first / uncached / capacity）にしたもの。
func faResult(t *trace, capacity, l int, faHit []bool) *result {
	res := &result{Variant: "fa", Capacity: capacity, Way: capacity, L: l, Packets: uint64(len(t.dst))}
	seen := map[uint64]struct{}{}
	for i, dst := range t.dst {
		cl := t.clen[i]
		var key uint64
		if cl > 0 {
			key = makeKey(dst, int(cl))
		}
		if faHit[i] {
			res.Hits++
		} else {
			g := groupOf(cl, l)
			_, wasSeen := seen[key]
			switch {
			case cl <= 0:
				res.Miss[g][1]++
			case !wasSeen:
				res.Miss[g][0]++
			default:
				res.Miss[g][4]++
			}
		}
		if cl > 0 {
			seen[key] = struct{}{}
		}
	}
	return res
}

// ---------------------------------------------------------------- main

func parseInts(s string) []int {
	var out []int
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		v, err := strconv.Atoi(f)
		if err != nil {
			panic(err)
		}
		out = append(out, v)
	}
	return out
}

func main() {
	var (
		traceFile = flag.String("trace", "", ".dstleaf file")
		name      = flag.String("name", "", "trace label used in output")
		maxPer    = flag.Int("max", 10_000_000, "packets to use (0 = all)")
		caps      = flag.String("capacity", "4096,8192,16384,32768,65536", "total entries (list)")
		way       = flag.Int("way", 8, "associativity")
		train     = flag.Int("train", 1_000_000, "packets used to choose L")
		fixedL    = flag.Int("fixed-l", 0, "use this L instead of choosing it (0 = choose)")
		sample    = flag.Int("sample-every", 100_000, "sample the duplicate share every N packets")
		window    = flag.Int("window", 100_000, "window (packets) for the set overflow share")
		outDir    = flag.String("out", "", "output dir")
		jobs      = flag.Int("jobs", 5, "parallel capacities")
	)
	flag.Parse()
	if *traceFile == "" || *name == "" || *outDir == "" {
		fmt.Fprintln(os.Stderr, "usage: match_breakdown -trace X.dstleaf -name LABEL -out DIR")
		os.Exit(2)
	}
	f, err := os.Open(*traceFile)
	if err != nil {
		panic(err)
	}
	t := readDstLeaf(f, *maxPer)
	f.Close()
	fmt.Fprintf(os.Stderr, "%s: %d packets\n", *name, len(t.dst))
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		panic(err)
	}

	capList := parseInts(*caps)
	outs := make([]capOut, len(capList))
	var wg sync.WaitGroup
	sem := make(chan struct{}, *jobs)
	for ci, c := range capList {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			l, lHits := chooseL(t, *train, c, *way)
			if *fixedL > 0 {
				l = *fixedL
			}
			// 照合用: 全 packet での L ごとの hit（variable_index_explore -mode static と比べる）
			lFull := map[int]uint64{}
			for ll := minTagLen; ll <= maxTagLen; ll++ {
				lFull[ll] = staticHits(t, len(t.dst), c, *way, ll)
			}
			fa := faHits(t, c)
			var rs []*result
			for _, v := range variants {
				r := run(t, c, *way, l, v, fa, *sample, *window)
				r.Trace = *name
				rs = append(rs, r)
			}
			fr := faResult(t, c, l, fa)
			fr.Trace = *name
			rs = append(rs, fr)
			outs[ci] = capOut{results: rs, lHits: lHits, lFull: lFull, l: l}
			fmt.Fprintf(os.Stderr, "%s cap=%d L=%d done\n", *name, c, l)
		}()
	}
	wg.Wait()

	slug := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-' {
			return r
		}
		return '_'
	}, *name)
	writeSummary(filepath.Join(*outDir, slug+"_summary.csv"), outs2results(outs))
	writeBreakdown(filepath.Join(*outDir, slug+"_breakdown.csv"), outs2results(outs))
	lf, err := os.Create(filepath.Join(*outDir, slug+"_static_l.csv"))
	if err != nil {
		panic(err)
	}
	fmt.Fprintln(lf, "trace,capacity,way,l,train_packets,train_hits,packets,hits,chosen")
	for ci, c := range capList {
		o := outs[ci]
		ls := make([]int, 0, len(o.lHits))
		for l := range o.lHits {
			ls = append(ls, l)
		}
		sort.Ints(ls)
		for _, l := range ls {
			fmt.Fprintf(lf, "%s,%d,%d,%d,%d,%d,%d,%d,%t\n", *name, c, *way, l, min(*train, len(t.dst)), o.lHits[l], len(t.dst), o.lFull[l], l == o.l)
		}
	}
	lf.Close()
}

// capOut は容量 1 つ分の出力。lHits は先頭 train packet、lFull は全 packet での L ごとの hit。
type capOut struct {
	results []*result
	lHits   map[int]uint64
	lFull   map[int]uint64
	l       int
}

func outs2results(outs []capOut) []*result {
	var rs []*result
	for _, o := range outs {
		rs = append(rs, o.results...)
	}
	return rs
}

func writeSummary(path string, rs []*result) {
	f, err := os.Create(path)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	fmt.Fprintln(f, "trace,variant,capacity,way,l,packets,hits,misses,miss_rate,dup_share,overflow_share,overflow_share_cached")
	for _, r := range rs {
		m := r.Packets - r.Hits
		fmt.Fprintf(f, "%s,%s,%d,%d,%d,%d,%d,%d,%.8f,%.6f,%.6f,%.6f\n", r.Trace, r.Variant, r.Capacity, r.Way, r.L,
			r.Packets, r.Hits, m, float64(m)/float64(r.Packets), r.DupShare, r.OverflowShare, r.OverflowShareCached)
	}
}

func writeBreakdown(path string, rs []*result) {
	f, err := os.Create(path)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	fmt.Fprintln(f, "trace,variant,capacity,l,packets,group,category,misses")
	for _, r := range rs {
		for g, gn := range groups {
			for c, cn := range categories {
				fmt.Fprintf(f, "%s,%s,%d,%d,%d,%s,%s,%d\n", r.Trace, r.Variant, r.Capacity, r.L, r.Packets, gn, cn, r.Miss[g][c])
			}
		}
	}
}
