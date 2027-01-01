// set_concentration_explore は、VPC のセット集中（p > L の entry が同じ /L ごとに 1 set へ集まる）を減らす
// index の案を、修論の条件（16-way、格納 prefix 長 /1〜/24、CRC32 index）で比べる軽量シミュレータ（#163）。
//
// p は挿入する entry の長さ（leaf 長を 1..24 に収めたもの）。総 entry 数はどの構成も同じ（victim だけ V entry 多い）。
// 検索の前に p は分からないので、案が検索に使うのは宛先 IP と表だけ。p を使うのはミスのあとの挿入だけ。
//
//   - vpc:      L 固定（本体の CacheIndexType=1500+L と同じ）
//   - nodup・noconc・oracle: 作れない比較用（本体の 1300+L、1400+L、50 と同じ）
//   - fa:       同じ entry 数の fully associative LRU
//   - bankN:    way を N 個の bank に等分し、bank ごとに違う L で index して並列に引く。比較器の数は 16 のまま
//   - fib:      宛先の上位 g bit で表を引いて L を決める（#124 の FIB だけから作った address 規則の表）
//   - adapt:    同じ形の表を実行中に調整する。セット集中の追い出しで L を伸ばし、重複格納で縮める
//   - victim:   vpc に V entry の fully associative の victim buffer を足す
package main

import (
	"bufio"
	"encoding/binary"
	"flag"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const (
	maxLen = 24
	lMin   = 8
)

type trace struct {
	dst  []uint32
	clen []int8               // 挿入する entry の長さ 1..24。入れない packet は -1
	hash [maxLen + 1][]uint32 // hash[L][i] = CRC32(dst の上位 L bit)
}

func readTrace(r io.Reader, maxPackets int) (*trace, error) {
	t := &trace{}
	br := bufio.NewReaderSize(r, 1<<22)
	var b [5]byte
	for maxPackets <= 0 || len(t.dst) < maxPackets {
		if _, err := io.ReadFull(br, b[:]); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		t.add(binary.LittleEndian.Uint32(b[:4]), int(int8(b[4])))
	}
	t.prepare()
	return t, nil
}

func (t *trace) add(dst uint32, leaf int) {
	c := int8(-1)
	if leaf >= 0 && leaf <= maxLen {
		c = int8(max(leaf, 1))
	}
	t.dst = append(t.dst, dst)
	t.clen = append(t.clen, c)
}

func crcPrefix(dst uint32, l int) uint32 {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], dst>>(32-l))
	return crc32.ChecksumIEEE(b[:])
}

func (t *trace) prepare() {
	var wg sync.WaitGroup
	for l := 1; l <= maxLen; l++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h := make([]uint32, len(t.dst))
			for i, d := range t.dst {
				h[i] = crcPrefix(d, l)
			}
			t.hash[l] = h
		}()
	}
	wg.Wait()
}

// ---------------------------------------------------------------- 共通の array

// line の mask が 0 なら invalid。ts は最後に使った packet 番号 + 1（invalid は 0 なので最初に選ばれる）。
type line struct{ net, mask, ts uint32 }

func maskOf(l int) uint32 { return ^uint32(0) << (32 - l) }

func find(ls []line, dst uint32) int {
	// 入る entry（leaf）は入れ子にならないので、一致は高々 1 種類
	for i := range ls {
		if ls[i].mask != 0 && (dst^ls[i].net)&ls[i].mask == 0 {
			return i
		}
	}
	return -1
}

func oldest(ls []line) int {
	v := 0
	for i := range ls {
		if ls[i].ts < ls[v].ts {
			v = i
		}
	}
	return v
}

type result struct {
	train, hits uint64
	short       uint64 // bank 方式で、p が最小の L より短く、重複格納になる bank しか選べなかった挿入の数
	dupInserts  uint64 // bank 方式で、同じ entry がすでに別の場所にあるのに入れた数（重複格納によるミス）
	lines, dups uint64 // bank 方式で、最後の packet のあとの有効な entry 数と、そのうち重複している分
	inserts     uint64 // bank 方式で、entry を入れた回数
	topInserts  uint64 // そのうち、最も多かった bank への回数（均等なら 1/bank 数）
}

type counter struct {
	result
	trainN int
}

func (c *counter) hit(i int) {
	c.hits++
	if i < c.trainN {
		c.train++
	}
}

// ---------------------------------------------------------------- packet ごとに L を 1 つ決めて 1 set だけ引く方式

type single struct {
	lenOf  func(i int) int
	onMiss func(i, l int, victim line) // 挿入したあとに呼ぶ
	victim int                         // victim buffer の entry 数
}

func runSingle(t *trace, capacity, way, trainN int, s single) result {
	nsets := uint32(capacity / way)
	a := make([]line, capacity)
	var vb []line
	if s.victim > 0 {
		vb = make([]line, s.victim)
	}
	c := counter{trainN: trainN}
	for i, dst := range t.dst {
		l := s.lenOf(i)
		base := int(t.hash[l][i]&(nsets-1)) * way
		set := a[base : base+way]
		now := uint32(i + 1)
		if k := find(set, dst); k >= 0 {
			set[k].ts = now
			c.hit(i)
			continue
		}
		if vb != nil {
			if k := find(vb, dst); k >= 0 { // victim buffer で hit: 追い出す entry と入れ替える
				c.hit(i)
				v := oldest(set)
				e := set[v]
				set[v] = line{vb[k].net, vb[k].mask, now}
				if e.mask != 0 {
					e.ts = now
				}
				vb[k] = e
				continue
			}
		}
		if p := int(t.clen[i]); p > 0 {
			v := oldest(set)
			e := set[v]
			m := maskOf(p)
			set[v] = line{dst & m, m, now}
			if vb != nil && e.mask != 0 {
				e.ts = now
				vb[oldest(vb)] = e
			}
			if s.onMiss != nil {
				s.onMiss(i, l, e)
			}
		}
	}
	return c.result
}

// ---------------------------------------------------------------- bank ごとに違う L

// nearestBank は昇順の ls のうち p に最も近いものの番号を返す。同じ近さなら long のとき長い方、そうでなければ短い方。
func nearestBank(ls []int, p int, long bool) int {
	best := 0
	for b := 1; b < len(ls); b++ {
		d, e := max(ls[b]-p, p-ls[b]), max(ls[best]-p, p-ls[best])
		if d < e || d == e && long {
			best = b
		}
	}
	return best
}

// nearestTwo は p に近い 2 bank（昇順なので必ず隣どうし）を [first, end) で返す。
func nearestTwo(ls []int, p int) (first, end int) {
	b := nearestBank(ls, p, true)
	if b == 0 || b+1 < len(ls) && ls[b+1]-p <= p-ls[b-1] {
		return b, min(b+2, len(ls))
	}
	return b - 1, b + 1
}

// runBanks の policy は挿入する bank の決め方。候補は L_b <= p の bank（重複格納にならない）。無ければ L が最小の bank。
//
//	lru:  候補の line 全体で最も古いもの
//	rr:   候補の bank を順番に選び、その中の LRU（bank をまたぐ時刻の比較が要らない）
//	deep: 候補のうち L が最大の bank
//	any:  p によらず全 bank で最も古いもの（重複格納を許す）
//	anyrr: p によらず全 bank を順番に選び、その中の LRU（重複格納を許す）
//	rand: 候補の bank を乱数で選び、その中の LRU。anyrand: 全 bank から乱数で選び、その中の LRU
//	nearlong・nearshort: L_b が p に最も近い bank（重複格納を許す）。同じ近さなら前者は L の長い方、後者は短い方
//	near2: p に近い 2 bank の line 全体で最も古いもの（同じ近さなら L の長い方を先に取る）
//	ほか: approx を参照（どれも全 bank が候補）
func runBanks(t *trace, capacity, way, trainN int, ls []int, policy string) result {
	nb := len(ls)
	w := way / nb
	nsets := uint32(capacity / way)
	a := make([]line, capacity)
	c := counter{trainN: trainN}
	rr := 0
	inserts := make([]uint64, nb)
	copies := map[line]uint64{} // 同じ entry（ts は 0 にそろえる）が今いくつ入っているか
	ap := newApprox(policy, capacity)
	rng := uint32(2463534242) // xorshift32。結果が毎回同じになるよう seed は固定
	random := func(n int) int {
		rng ^= rng << 13
		rng ^= rng >> 17
		rng ^= rng << 5
		return int(uint64(rng) * uint64(n) >> 32)
	}
	var base [16]int
	for i, dst := range t.dst {
		now := uint32(i + 1)
		hit := false
		for b, l := range ls {
			base[b] = (b*int(nsets) + int(t.hash[l][i]&(nsets-1))) * w
			set := a[base[b] : base[b]+w]
			if k := find(set, dst); k >= 0 {
				set[k].ts = now
				if ap != nil {
					ap.touch(base[b] + k)
				}
				hit = true
				break
			}
		}
		if hit {
			c.hit(i)
			continue
		}
		p := int(t.clen[i])
		if p <= 0 {
			continue
		}
		n := 0 // ls は昇順なので、候補は先頭の n 個
		for n < nb && ls[n] <= p {
			n++
		}
		if n == 0 {
			c.short++
			n = 1
		}
		first := 0
		switch policy {
		case "lru":
		case "any":
			n = nb
		case "deep":
			first = n - 1
		case "nearlong", "nearshort":
			first = nearestBank(ls, p, policy == "nearlong")
			n = first + 1
		case "near2":
			first, n = nearestTwo(ls, p)
		case "rr":
			first = rr % n
			n = first + 1
			rr++
		case "rand":
			first = random(n)
			n = first + 1
		case "anyrand":
			first = random(nb)
			n = first + 1
		case "anyrr":
			first = rr % nb
			n = first + 1
			rr++
		default:
			if ap == nil {
				panic("unknown policy " + policy)
			}
		}
		best := -1
		for b := first; b < n; b++ {
			k := base[b] + oldest(a[base[b]:base[b]+w])
			if best < 0 || a[k].ts < a[best].ts {
				best = k
			}
		}
		if ap != nil {
			best = ap.pick(a, base[:nb], w)
			ap.inserted(best)
		}
		if e := a[best]; e.mask != 0 {
			e.ts = 0
			if copies[e]--; copies[e] == 0 {
				delete(copies, e)
			}
		}
		m := maskOf(p)
		e := line{dst & m, m, 0}
		if copies[e] > 0 {
			c.dupInserts++
		}
		copies[e]++
		e.ts = now
		a[best] = e
		inserts[best/(int(nsets)*w)]++
	}
	c.topInserts = slices.Max(inserts)
	for _, k := range inserts {
		c.inserts += k
	}
	for _, k := range copies {
		c.lines += k
		c.dups += k - 1
	}
	return c.result
}

// ---------------------------------------------------------------- 実行中に調整する領域表

// adaptTable は宛先の上位 g bit ごとに L と符号付きカウンタを持つ。学習はミスのときだけ。
//   - p > L で、追い出した entry が挿入した entry と同じ /L の下にある（セット集中）: +1。thr に達したら L を 1 伸ばす
//   - p < L（重複格納）: −1。−thr に達したら L を 1 縮める
//
// L を変えたときに古い set に残った entry は、中身は正しいので消さず、LRU で消えるのを待つ。
type adaptTable struct {
	g, thr int
	l      []uint8
	c      []int8
}

func newAdapt(g, thr, init int) *adaptTable {
	a := &adaptTable{g: g, thr: thr, l: make([]uint8, 1<<g), c: make([]int8, 1<<g)}
	for i := range a.l {
		a.l[i] = uint8(init)
	}
	return a
}

func (a *adaptTable) update(dst uint32, p, l int, victim line) {
	r := dst >> (32 - a.g)
	m := maskOf(l)
	switch {
	case p < l:
		a.c[r]--
	case p > l && victim.mask&m == m && (victim.net^dst)&m == 0:
		a.c[r]++
	}
	if int(a.c[r]) >= a.thr {
		a.c[r] = 0
		if a.l[r] < maxLen {
			a.l[r]++
		}
	} else if int(a.c[r]) <= -a.thr {
		a.c[r] = 0
		if a.l[r] > lMin {
			a.l[r]--
		}
	}
}

// readPacked は #124 の packed 表（1 項目 4 bit、L−9、下位 nibble が先）を読む。
func readPacked(path string, g int) ([]uint8, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) != 1<<g/2 {
		return nil, fmt.Errorf("%s: %d byte、期待は %d", path, len(b), 1<<g/2)
	}
	out := make([]uint8, 1<<g)
	for i := range out {
		out[i] = b[i/2]>>(4*(i%2))&15 + 9
	}
	return out, nil
}

// ---------------------------------------------------------------- fully associative LRU

func runFA(t *trace, capacity, trainN int) result {
	c := counter{trainN: trainN}
	faEach(t, capacity, c.hit)
	return c.result
}

// faEach は、同じ entry 数の fully associative LRU で hit した packet ごとに hit を呼ぶ。
func faEach(t *trace, capacity int, hit func(i int)) {
	type node struct {
		key        uint64
		prev, next int32
	}
	// nodes[0] は番兵（next が MRU、prev が LRU）
	nodes := make([]node, 1, capacity+1)
	pos := make(map[uint64]int32, capacity)
	unlink := func(i int32) {
		n := nodes[i]
		nodes[n.prev].next, nodes[n.next].prev = n.next, n.prev
	}
	front := func(i int32) {
		h := nodes[0].next
		nodes[i].prev, nodes[i].next = 0, h
		nodes[h].prev, nodes[0].next = i, i
	}
	for i, dst := range t.dst {
		p := int(t.clen[i])
		if p <= 0 {
			continue
		}
		key := uint64(dst&maskOf(p))<<8 | uint64(p)
		if k, ok := pos[key]; ok {
			unlink(k)
			front(k)
			hit(i)
			continue
		}
		var k int32
		if len(nodes) <= capacity {
			k = int32(len(nodes))
			nodes = append(nodes, node{})
		} else {
			k = nodes[0].prev
			unlink(k)
			delete(pos, nodes[k].key)
		}
		nodes[k].key = key
		pos[key] = k
		front(k)
	}
}

// ---------------------------------------------------------------- 構成の一覧

type job struct {
	family, config string
	run            func(capacity int) result
}

func joinInts(v []int) string { return strings.Trim(strings.ReplaceAll(fmt.Sprint(v), " ", "+"), "[]") }

func subsets(v []int, k int) [][]int {
	if k == 0 {
		return [][]int{nil}
	}
	var out [][]int
	for i := range v {
		for _, r := range subsets(v[i+1:], k-1) {
			out = append(out, append([]int{v[i]}, r...))
		}
	}
	return out
}

func jobs(t *trace, way, trainN int, fibDir string) ([]job, error) {
	var js []job
	add := func(f, c string, run func(int) result) { js = append(js, job{f, c, run}) }
	one := func(f, c string, mk func() single) {
		add(f, c, func(capacity int) result { return runSingle(t, capacity, way, trainN, mk()) })
	}
	entryLen := func(i int) int { // 入れない packet は必ずミスなので、どの set を引いてもよい
		if t.clen[i] > 0 {
			return int(t.clen[i])
		}
		return maxLen
	}
	var all []int
	for l := lMin; l <= maxLen; l++ {
		all = append(all, l)
		c := fmt.Sprintf("L=%d", l)
		one("vpc", c, func() single { return single{lenOf: func(int) int { return l }} })
		one("nodup", c, func() single { return single{lenOf: func(i int) int { return min(entryLen(i), l) }} })
		one("noconc", c, func() single { return single{lenOf: func(i int) int { return max(entryLen(i), l) }} })
		for _, v := range []int{64, 256} {
			one(fmt.Sprintf("victim%d", v), c, func() single { return single{lenOf: func(int) int { return l }, victim: v} })
		}
	}
	one("oracle", "p", func() single { return single{lenOf: entryLen} })
	add("fa", "fa", func(capacity int) result { return runFA(t, capacity, trainN) })
	bankSets := func(n int, sets [][]int, policies ...string) {
		for _, ls := range sets {
			for _, pol := range policies {
				add(fmt.Sprintf("bank%d-%s", n, pol), "L="+joinInts(ls), func(capacity int) result {
					return runBanks(t, capacity, way, trainN, ls, pol)
				})
			}
		}
	}
	bank := func(n int, from []int, policies ...string) { bankSets(n, subsets(from, n), policies...) }
	// windows は連続した n 個の L（lo..hi の範囲）の組をすべて返す
	windows := func(n, lo, hi int) [][]int {
		var out [][]int
		for s := lo; s+n-1 <= hi; s++ {
			var v []int
			for l := s; l < s+n; l++ {
				v = append(v, l)
			}
			out = append(out, v)
		}
		return out
	}
	even := []int{8, 10, 12, 14, 16, 18, 20, 22, 24}
	bank(2, all, "lru", "rr", "deep", "any")
	bank(4, even, "lru", "rr", "deep", "nearlong", "nearshort", "near2", "any", "anyrr", "rand", "anyrand", "nru", "nrulru",
		"t2x1", "t2x2", "t2x4", "t4x1", "t4x2", "t4x4", "t6x1", "t6x2", "t6x4", "t8x1", "t8x2", "t8x4", "h2x2", "h4x2")
	// 8 bank（2-way）と 16 bank（1-way）。L は偶数から 8 個、または連続した長さ
	bankSets(8, append(subsets(even, 8), windows(8, 9, 24)...), "lru", "any", "t4x1")
	bankSets(16, windows(16, 1, 24), "any", "t4x1")
	for _, g := range []int{8, 10, 12, 14, 16} {
		if fibDir != "" {
			tab, err := readPacked(filepath.Join(fibDir, fmt.Sprintf("fib-address-g%d.packed", g)), g)
			if err != nil {
				return nil, err
			}
			one(fmt.Sprintf("fib-g%d", g), "address", func() single {
				return single{lenOf: func(i int) int { return int(tab[t.dst[i]>>(32-g)]) }}
			})
		}
		for _, thr := range []int{1, 2, 4, 8, 16, 32} {
			for _, init := range []int{12, 16, 18} {
				one(fmt.Sprintf("adapt-g%d", g), fmt.Sprintf("thr=%d;init=%d", thr, init), func() single {
					a := newAdapt(g, thr, init)
					return single{
						lenOf:  func(i int) int { return int(a.l[t.dst[i]>>(32-g)]) },
						onMiss: func(i, l int, v line) { a.update(t.dst[i], int(t.clen[i]), l, v) },
					}
				})
			}
		}
	}
	return js, nil
}

func main() {
	in := flag.String("trace", "", ".dstleaf（5 byte/packet）")
	name := flag.String("name", "", "trace の label")
	out := flag.String("out", "", "出力 CSV")
	fib := flag.String("fib-dir", "", "#124 の packed 表の directory（空なら fib は回さない）")
	maxP := flag.Int("max", 10_000_000, "使う packet 数")
	trainN := flag.Int("train", 1_000_000, "構成を選ぶのに使う先頭の packet 数")
	way := flag.Int("way", 16, "way 数")
	par := flag.Int("jobs", 14, "並列数")
	only := flag.String("only", "", "回す family の正規表現（空なら全部）")
	mpcOut := flag.String("mpc-layers", "", "指定すると、方式の比較の代わりに MPC の層ごとの hit 数を出す CSV")
	whyOut := flag.String("why", "", "指定すると、方式の比較の代わりに、4 bank でミスが減る理由を測った CSV を出す")
	clockOut := flag.String("clock", "", "指定すると、方式の比較の代わりに、時刻の細かさと bit 数を変えて測った CSV を出す")
	bank16Out := flag.String("bank16", "", "指定すると、方式の比較の代わりに、L の種類・hash・追い出し方を分けて測った CSV を出す")
	causeOut := flag.String("cause", "", "指定すると、方式の比較の代わりに、今の VPC のミスの原因と、同じ packet がほかの方式で hit したかを突き合わせた CSV を出す")
	knockOut := flag.String("knock", "", "指定すると、方式の比較の代わりに、bank 共有方式から L_i の長い bank・短い bank を外して測った CSV を出す")
	knockRef := flag.String("knock-ref", "", "-knock で使う L_i を読む、-cause の CSV")
	longOut := flag.String("long", "", "指定すると、方式の比較の代わりに、経路の長さごとのミス・挿入・hit を数えた CSV を出す（L_i は -knock-ref から読む）")
	flag.Parse()
	die := func(err error) {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	f, err := os.Open(*in)
	die(err)
	t, err := readTrace(f, *maxP)
	die(err)
	f.Close()
	if *mpcOut != "" {
		die(writeLayers(t, *name, *mpcOut, []int{4096, 8192, 16384, 32768, 65536}, []int{4, 16}, *trainN, *par))
		return
	}
	if *whyOut != "" {
		die(writeWhy(t, *name, *whyOut, []int{4096, 8192, 16384, 32768, 65536}, *way, *trainN, *par))
		return
	}
	if *clockOut != "" {
		die(writeClock(t, *name, *clockOut, []int{4096, 8192, 16384, 32768, 65536}, *way, *trainN, *par))
		return
	}
	if *knockOut != "" {
		die(writeKnock(t, *name, *knockRef, *knockOut, *way, *par))
		return
	}
	if *longOut != "" {
		die(writeLong(t, *name, *knockRef, *longOut, *way, *par))
		return
	}
	if *causeOut != "" {
		die(writeCause(t, *name, *causeOut, []int{4096, 8192, 16384, 32768, 65536}, *way, *trainN, *par))
		return
	}
	if *bank16Out != "" {
		die(writeBank16(t, *name, *bank16Out, []int{4096, 8192, 16384, 32768, 65536}, *way, *trainN, *par))
		return
	}
	js, err := jobs(t, *way, *trainN, *fib)
	die(err)
	re, err := regexp.Compile(*only)
	die(err)
	js = slices.DeleteFunc(js, func(j job) bool { return !re.MatchString(j.family) })
	caps := []int{4096, 8192, 16384, 32768, 65536}
	res := make([]result, len(js)*len(caps))
	var wg sync.WaitGroup
	sem := make(chan struct{}, *par)
	for k := range res {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			res[k] = js[k%len(js)].run(caps[k/len(js)])
			<-sem
		}()
	}
	wg.Wait()
	w, err := os.Create(*out)
	die(err)
	bw := bufio.NewWriter(w)
	fmt.Fprintln(bw, "trace,capacity,way,family,config,packets,hits,train_packets,train_hits,short_inserts,dup_inserts,lines_end,dup_lines_end,inserts,top_bank_inserts")
	for k, r := range res {
		j := js[k%len(js)]
		fmt.Fprintf(bw, "%s,%d,%d,%s,%s,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d\n", *name, caps[k/len(js)], *way, j.family, j.config,
			len(t.dst), r.hits, min(*trainN, len(t.dst)), r.train, r.short, r.dupInserts, r.lines, r.dups, r.inserts, r.topInserts)
	}
	die(bw.Flush())
	die(w.Close())
}
