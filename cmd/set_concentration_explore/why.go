package main

import (
	"bufio"
	"fmt"
	"math/bits"
	"os"
	"sync"
)

// why は、bank ごとに違う L で引く方式のミスが減る理由を測る（#169）。
//
// 古さは「最後に使ってからの挿入（ミス）回数 / 容量」で測る。fully associative LRU なら追い出す entry の古さはほぼ 1 以上なので、
// それよりずっと若い entry を追い出していれば、その場所（set）だけが混んでいたことになる。
type whySpec struct {
	name   string
	ls     []int
	salted bool   // bank ごとに違う hash にする（同じ L でも set の組み合わせが変わる skew だけの効果を見る）
	policy string // lru: 16 個で最古、bankrand: bank を乱数で選びその中の最古、bankrandfree: 同じだが空きを先に埋める、wayrand: 16 個から乱数（空きを先に埋める）
}

// ageEdges は古さの区切り。ageBin は 0..len(ageEdges)。
var ageEdges = []float64{0.125, 0.25, 0.5, 1, 2}

const nAge = 6

func ageBin(age float64) int {
	b := 0
	for b < len(ageEdges) && age >= ageEdges[b] {
		b++
	}
	return b
}

const youngBins = 2 // 古さ 1/4 未満を「若い」とする

type whyStats struct {
	misses  uint64
	nostore uint64       // 入れない packet
	cold    uint64       // 初めて来た経路
	dup     uint64       // 別の set には同じ entry がある
	again   [nAge]uint64 // 前に追い出した経路。追い出したときの古さごと
	early   uint64       // again のうち、もっと古い候補があったのに追い出したもの
	victim  [nAge]uint64 // 追い出した entry の古さ
	crowded [17]uint64   // 満杯の候補の中で、最古の entry が若い（古さ 1/4 未満の）bank の数
	inserts [16][maxLen + 1]uint64
	hits    [16][maxLen + 1]uint64
	full    uint64 // 空きがなく追い出した回数
}

func mix32(x uint32) uint32 {
	x ^= x >> 16
	x *= 0x85ebca6b
	x ^= x >> 13
	x *= 0xc2b2ae35
	return x ^ x>>16
}

func runWhy(t *trace, capacity, way int, s whySpec) whyStats {
	type evicted struct {
		bin   uint8
		early bool
	}
	nb := len(s.ls)
	w := way / nb
	nsets := uint32(capacity / way)
	a := make([]line, capacity)
	last := make([]uint32, capacity) // 最後に使ったときの挿入回数
	inserted := uint32(0)
	copies := map[uint64]int{}
	gone := map[uint64]evicted{}
	keyOf := func(l line) uint64 { return uint64(l.net)<<8 | uint64(bits.OnesCount32(l.mask)) }
	rng := uint32(2463534242) // runBanks と同じ乱数列
	random := func(n int) int {
		rng ^= rng << 13
		rng ^= rng >> 17
		rng ^= rng << 5
		return int(uint64(rng) * uint64(n) >> 32)
	}
	var st whyStats
	var base [16]int
	for i, dst := range t.dst {
		now := uint32(i + 1)
		hit := false
		for b, l := range s.ls {
			h := t.hash[l][i]
			if s.salted {
				h = mix32(h + uint32(b+1)*0x9e3779b9)
			}
			base[b] = (b*int(nsets) + int(h&(nsets-1))) * w
			if hit {
				continue
			}
			if k := find(a[base[b]:base[b]+w], dst); k >= 0 {
				k += base[b]
				a[k].ts, last[k] = now, inserted
				st.hits[b][bits.OnesCount32(a[k].mask)]++
				hit = true
			}
		}
		if hit {
			continue
		}
		st.misses++
		p := int(t.clen[i])
		if p <= 0 {
			st.nostore++
			continue
		}
		// bank ごとの最古と、16 個全体の最古
		var old [16]int
		best, bank := -1, 0
		for b := range nb {
			old[b] = base[b] + oldest(a[base[b]:base[b]+w])
			if best < 0 || a[old[b]].ts < a[best].ts {
				best, bank = old[b], b
			}
		}
		oldestTS := a[best].ts
		age := func(k int) float64 { return float64(inserted-last[k]) / float64(capacity) }
		if oldestTS != 0 {
			n := 0
			for b := range nb {
				if ageBin(age(old[b])) < youngBins {
					n++
				}
			}
			st.crowded[n]++
		}
		switch s.policy {
		case "lru":
		case "bankrand":
			bank = random(nb)
			best = old[bank]
		case "bankrandfree":
			if oldestTS != 0 { // 空きがあれば bank によらず先に埋める
				bank = random(nb)
				best = old[bank]
			}
		case "wayrand":
			if oldestTS != 0 {
				r := random(way)
				bank = r / w
				best = base[bank] + r%w
			}
		default:
			panic("unknown policy " + s.policy)
		}
		m := maskOf(p)
		e := line{dst & m, m, now}
		k := keyOf(e)
		if copies[k] > 0 {
			st.dup++
		} else if g, ok := gone[k]; ok {
			st.again[g.bin]++
			if g.early {
				st.early++
			}
			delete(gone, k)
		} else {
			st.cold++
		}
		if v := a[best]; v.mask != 0 {
			bin := ageBin(age(best))
			st.full++
			st.victim[bin]++
			vk := keyOf(v)
			if copies[vk]--; copies[vk] == 0 {
				delete(copies, vk)
				gone[vk] = evicted{uint8(bin), v.ts != oldestTS}
			}
		}
		copies[k]++
		inserted++
		a[best], last[best] = e, inserted
		st.inserts[bank][p]++
	}
	return st
}

func (t *trace) first(n int) *trace {
	n = min(n, len(t.dst))
	r := &trace{dst: t.dst[:n], clen: t.clen[:n]}
	for l := 1; l <= maxLen; l++ {
		r.hash[l] = t.hash[l][:n]
	}
	return r
}

// writeWhy は、構成を先頭 trainN packet のミスで選び（今の VPC と同じ選び方）、全 packet で測って縦長の CSV に書く。
func writeWhy(t *trace, name, path string, caps []int, way, trainN, par int) error {
	head := t.first(trainN)
	same := func(l int) []int { return []int{l, l, l, l} }
	var sames [][]int
	for l := lMin; l <= maxLen; l++ {
		sames = append(sames, same(l))
	}
	diffs := subsets([]int{8, 10, 12, 14, 16, 18, 20, 22, 24}, 4)
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	fmt.Fprintln(w, "trace,capacity,config,L,stat,key1,key2,value")
	for _, c := range caps {
		sem := make(chan struct{}, par)
		pick := func(cands [][]int, salted bool, policy string) []int {
			miss := make([]uint64, len(cands))
			var wg sync.WaitGroup
			for i := range cands {
				wg.Add(1)
				sem <- struct{}{}
				go func() {
					defer wg.Done()
					miss[i] = runWhy(head, c, way, whySpec{"", cands[i], salted, policy}).misses
					<-sem
				}()
			}
			wg.Wait()
			b := 0
			for i := range miss {
				if miss[i] < miss[b] {
					b = i
				}
			}
			return cands[b]
		}
		vpc := pick(sames, false, "lru")
		skew := pick(sames, true, "lru")
		bank := pick(diffs, false, "lru")
		own := pick(diffs, false, "bankrand")
		specs := []whySpec{
			{"vpc", vpc, false, "lru"},
			{"vpc-bankrand", vpc, false, "bankrand"}, // 16-way を 4 way ずつに区切り、区切りを乱数で選ぶ
			{"vpc-wayrand", vpc, false, "wayrand"},
			{"skew", skew, true, "lru"},
			{"skew-vpcL", vpc, true, "lru"},
			{"bank4", bank, false, "lru"},
			{"bank4-bankrand", bank, false, "bankrand"},
			{"bank4-wayrand", bank, false, "wayrand"},
			{"bank4-bankrand-own", own, false, "bankrand"}, // L の組も乱数用に選び直す（これまでの anyrand と同じ）
		}
		res := make([]whyStats, len(specs))
		var wg sync.WaitGroup
		for i := range specs {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				res[i] = runWhy(t, c, way, specs[i])
				<-sem
			}()
		}
		wg.Wait()
		for i, s := range specs {
			r := res[i]
			put := func(stat string, k1, k2 int, v uint64) {
				fmt.Fprintf(w, "%s,%d,%s,L=%s,%s,%d,%d,%d\n", name, c, s.name, joinInts(s.ls), stat, k1, k2, v)
			}
			put("packets", 0, 0, uint64(len(t.dst)))
			put("misses", 0, 0, r.misses)
			put("nostore", 0, 0, r.nostore)
			put("cold", 0, 0, r.cold)
			put("dup", 0, 0, r.dup)
			put("early", 0, 0, r.early)
			put("full", 0, 0, r.full)
			for b := range nAge {
				put("again", b, 0, r.again[b])
				put("victim", b, 0, r.victim[b])
			}
			for n := 0; n <= len(s.ls); n++ {
				put("crowded", n, 0, r.crowded[n])
			}
			for b, l := range s.ls {
				for p := 1; p <= maxLen; p++ {
					if r.inserts[b][p]+r.hits[b][p] > 0 {
						put(fmt.Sprintf("inserts%d", b), l, p, r.inserts[b][p])
						put(fmt.Sprintf("hits%d", b), l, p, r.hits[b][p])
					}
				}
			}
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Close()
}
