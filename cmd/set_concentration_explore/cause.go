package main

import (
	"bufio"
	"bytes"
	"cmp"
	"fmt"
	"os"
	"slices"
	"sync"
)

// cause は、今の VPC のミスを 1 回ごとに原因で分け、同じ packet がほかの方式で hit したかを突き合わせる（#169）。
//
// 原因は bit の組で残し、どの順に割り当てるかは集計側で決める。
//   - cNostore: 入れない packet
//   - cCold:    初めて来た経路
//   - cDup:     同じ経路が別の set に入っている（重複格納）
//   - cFirst:   L_p < L_i で、上位 L_i bit がこの値の packet は初めて（重複格納。ほかの copy はもう追い出された）
//   - cSame:    set が無限にあり、上位 L_i bit ごとに専用の 16 way があってもミスする（同一入力衝突。hash や容量では消えない）
//   - cFA:      同じ entry 数の fully associative LRU でもミスする
const (
	cNostore = 1 << iota
	cCold
	cDup
	cFirst
	cSame
	cFA
	cAll
)

// otherNames の順に、hit した方式の bit を立てる。
var otherNames = []string{"skew-vpcL", "skew", "bank4"}

type causeStats struct {
	misses uint64
	count  [cAll][128]uint64 // VPC がミスした packet。原因、ほかの方式の hit
	onHit  [128]uint64       // VPC が hit した packet
	// 初回・重複格納以外のミスについて、追い出されたときに set に残った 16 個のうち、上位 L_i bit が同じだった数
	younger [17][128]uint64
	same    map[uint32]uint64 // cSame のミスの数。上位 L_i bit ごと
}

func countTrue(v []bool) (n uint64) {
	for _, x := range v {
		if x {
			n++
		}
	}
	return
}

func routeKey(dst uint32, p int) uint64 { return uint64(dst&maskOf(p))<<8 | uint64(p) }

// bankHits は、bank ごとに ls の長さで引き、16 個の中で最古を追い出す方式の packet ごとの hit を返す。
func bankHits(t *trace, capacity, way int, ls []int, salted bool) []bool {
	nb := len(ls)
	w, nsets := way/nb, uint32(capacity/way)
	a := make([]line, capacity)
	hits := make([]bool, len(t.dst))
	base := make([]int, nb)
	for i, dst := range t.dst {
		now := uint32(i + 1)
		for b, l := range ls {
			h := t.hash[l][i]
			if salted {
				h = mix32(h + uint32(b+1)*0x9e3779b9)
			}
			base[b] = (b*int(nsets) + int(h&(nsets-1))) * w
			if k := find(a[base[b]:base[b]+w], dst); k >= 0 {
				a[base[b]+k].ts = now
				hits[i] = true
				break
			}
		}
		p := int(t.clen[i])
		if hits[i] || p <= 0 {
			continue
		}
		best := -1
		for _, s := range base {
			if k := s + oldest(a[s:s+w]); best < 0 || a[k].ts < a[best].ts {
				best = k
			}
		}
		a[best] = line{dst & maskOf(p), maskOf(p), now}
	}
	return hits
}

// private は、上位 l bit の値ごとに専用の way 個の LRU を持つ（set が無限にある VPC）。
type private struct {
	l, way int
	sets   map[uint32][]uint64 // 先頭が最新
}

// access は、この set を初めて使うかと、hit したかを返す。
func (v *private) access(dst uint32, p int) (first, hit bool) {
	g, key := dst>>(32-v.l), routeKey(dst, p)
	s, ok := v.sets[g]
	k := slices.Index(s, key)
	hit = k >= 0
	if !hit {
		if len(s) < v.way {
			s = append(s, 0)
		}
		k = len(s) - 1
	}
	copy(s[1:k+1], s[:k])
	s[0] = key
	v.sets[g] = s
	return !ok, hit
}

func runCause(t *trace, capacity, way, l int, fa []bool, others [][]bool) causeStats {
	st := causeStats{same: map[uint32]uint64{}}
	nsets := uint32(capacity / way)
	a := make([]line, capacity)
	plen := make([]uint8, capacity)
	copies := map[uint64]int{}
	seen := map[uint64]bool{}
	inf := &private{l, way, map[uint32][]uint64{}}
	type place struct {
		set uint32
		key uint64
	}
	gone := map[place]uint8{} // 追い出したときに set に残った、上位 l bit が同じ entry の数
	lm := maskOf(l)
	for i, dst := range t.dst {
		now := uint32(i + 1)
		hb := 0
		for k, o := range others {
			if o[i] {
				hb |= 1 << k
			}
		}
		p := int(t.clen[i])
		first, infHit := false, false
		if p > 0 {
			first, infHit = inf.access(dst, p)
		}
		set := t.hash[l][i] & (nsets - 1)
		s := a[int(set)*way : int(set+1)*way]
		if k := find(s, dst); k >= 0 {
			s[k].ts = now
			st.onHit[hb]++
			continue
		}
		st.misses++
		if p <= 0 {
			st.count[cNostore][hb]++
			continue
		}
		key := routeKey(dst, p)
		c := 0
		if !seen[key] {
			c |= cCold
			seen[key] = true
		}
		if copies[key] > 0 {
			c |= cDup
		}
		if first && p < l {
			c |= cFirst
		}
		if !first && !infHit {
			c |= cSame
		}
		if !fa[i] {
			c |= cFA
		}
		st.count[c][hb]++
		if c&(cCold|cDup|cFirst) == 0 {
			n, ok := gone[place{set, key}]
			if !ok {
				panic("初回でないのに、この set から追い出した記録がない")
			}
			st.younger[n][hb]++
			if c&cSame != 0 {
				st.same[dst>>(32-l)]++
			}
		}
		v := oldest(s)
		old, oldP := s[v], plen[int(set)*way+v]
		s[v] = line{dst & maskOf(p), maskOf(p), now}
		plen[int(set)*way+v] = uint8(p)
		copies[key]++
		if old.mask != 0 {
			vk := routeKey(old.net, int(oldP))
			if copies[vk]--; copies[vk] == 0 {
				delete(copies, vk)
			}
			n := uint8(0)
			for _, e := range s {
				if int(oldP) >= l && e.mask&lm == lm && (e.net^old.net)&lm == 0 {
					n++
				}
			}
			gone[place{set, vk}] = n
		}
	}
	return st
}

// writeCause は、L を先頭 trainN packet のミスで選び（bank16 と同じ）、全 packet で突き合わせて縦長の CSV に書く。
// group には、同一入力衝突のミスが多かった「上位 L_i bit が同じ経路の組」を順位だけで書く（address は書かない）。
func writeCause(t *trace, name, path string, caps []int, way, trainN, par int) error {
	head := t.first(trainN)
	var one [][]int
	for l := lMin; l <= maxLen; l++ {
		one = append(one, []int{l, l, l, l})
	}
	four := subsets([]int{8, 10, 12, 14, 16, 18, 20, 22, 24}, 4)
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	sem := make(chan struct{}, par) // 容量をまたいで、同時に動く計算は par 個まで
	bufs := make([]bytes.Buffer, len(caps))
	runCap := func(w *bytes.Buffer, c int) {
		put := func(kind string, k1, k2, k3 any, v uint64) {
			fmt.Fprintf(w, "%s,%d,%s,%v,%v,%v,%d\n", name, c, kind, k1, k2, k3, v)
		}
		pick := func(cands [][]int, salted bool) []int {
			miss := make([]uint64, len(cands))
			var wg sync.WaitGroup
			for i := range cands {
				wg.Add(1)
				sem <- struct{}{}
				go func() {
					defer wg.Done()
					miss[i] = runWhy(head, c, way, whySpec{"", cands[i], salted, "lru"}).misses
					<-sem
				}()
			}
			wg.Wait()
			return cands[slices.Index(miss, slices.Min(miss))]
		}
		vpc, skew, bank := pick(one, false), pick(one, true), pick(four, false)
		l := vpc[0]
		others := make([][]bool, 3)
		fa := make([]bool, len(t.dst))
		var wg sync.WaitGroup
		for _, fn := range []func(){
			func() { others[0] = bankHits(t, c, way, vpc, true) },
			func() { others[1] = bankHits(t, c, way, skew, true) },
			func() { others[2] = bankHits(t, c, way, bank, false) },
			func() { faEach(t, c, func(i int) { fa[i] = true }) },
		} {
			wg.Add(1)
			sem <- struct{}{}
			go func() { defer wg.Done(); fn(); <-sem }()
		}
		wg.Wait()
		sem <- struct{}{}
		st := runCause(t, c, way, l, fa, others)
		<-sem
		put("packets", 0, 0, 0, uint64(len(t.dst)))
		put("misses", "vpc", l, 0, st.misses)
		for k, ls := range [][]int{vpc, skew, bank} {
			m := uint64(0)
			for _, h := range others[k] {
				if !h {
					m++
				}
			}
			put("misses", otherNames[k], joinInts(ls), 0, m)
		}
		for m := range cAll {
			for hb, v := range st.count[m] {
				if v > 0 {
					put("cause", m, hb, 0, v)
				}
			}
		}
		for hb, v := range st.onHit {
			put("vpchit", hb, 0, 0, v)
		}
		for n := range st.younger {
			for hb, v := range st.younger[n] {
				if v > 0 {
					put("younger", n, hb, 0, v)
				}
			}
		}
		type group struct {
			id uint32
			n  uint64
		}
		var gs []group
		for id, n := range st.same {
			gs = append(gs, group{id, n})
		}
		slices.SortFunc(gs, func(x, y group) int { return cmp.Or(cmp.Compare(y.n, x.n), cmp.Compare(x.id, y.id)) })
		put("groups", 0, 0, 0, uint64(len(gs)))
		top := gs[:min(10, len(gs))]
		rank := map[uint32]int{}
		for r, g := range top {
			rank[g.id] = r
		}
		sem <- struct{}{}
		own := bankHits(t, c, way, []int{l}, false) // 今の VPC（1 bank）の packet ごとの hit
		<-sem
		if n := uint64(len(own)); n-countTrue(own) != st.misses {
			panic("今の VPC のミス数が、原因を分けた側と合わない")
		}
		type info struct {
			packets uint64
			vpcMiss uint64
			miss    [3]uint64
			routes  map[uint64]bool
			inputs  [4]map[uint32]bool // bank ごとの、上位 L bit の値の種類（hash への入力の種類）
		}
		in := make([]info, len(top))
		for r := range in {
			in[r].routes = map[uint64]bool{}
			for b := range in[r].inputs {
				in[r].inputs[b] = map[uint32]bool{}
			}
		}
		for i, dst := range t.dst {
			r, ok := rank[dst>>(32-l)]
			p := int(t.clen[i])
			if !ok || p <= 0 {
				continue
			}
			g := &in[r]
			g.packets++
			g.routes[routeKey(dst, p)] = true
			if !own[i] {
				g.vpcMiss++
			}
			for k := range others {
				if !others[k][i] {
					g.miss[k]++
				}
			}
			for b, bl := range bank {
				g.inputs[b][dst>>(32-bl)] = true
			}
		}
		for r, g := range in {
			put("group", r, "same", 0, top[r].n)
			put("group", r, "packets", 0, g.packets)
			put("group", r, "routes", 0, uint64(len(g.routes)))
			put("group", r, "miss", "vpc", g.vpcMiss)
			for k, n := range otherNames {
				put("group", r, "miss", n, g.miss[k])
			}
			for b, bl := range bank {
				put("group", r, "inputs", bl, uint64(len(g.inputs[b])))
			}
		}
	}
	var wg sync.WaitGroup
	for i, c := range caps {
		wg.Add(1)
		go func() { defer wg.Done(); runCap(&bufs[i], c) }()
	}
	wg.Wait()
	w := bufio.NewWriter(f)
	fmt.Fprintln(w, "trace,capacity,kind,k1,k2,k3,value")
	for i := range bufs {
		w.Write(bufs[i].Bytes())
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Close()
}
