package main

import (
	"bufio"
	"fmt"
	"os"
	"slices"
	"sync"
)

// long は、経路の長さ L_p ごとに、どの構成でミスし、どの bank に入り、どの bank で hit したかを数える（#169）。
// 長い経路（上位 L_i bit が同じになりやすい）と短い経路（宛先ごとに別の set に分かれる）を別々に比べるため。
//
// crowded は、今の VPC の L_i で見て、上位 L_i bit が同じで L_p > L_i の経路が、trace 全体で way 数より多い組に入る経路。
// 今の VPC では、その組の経路は hash や容量によらず全部 1 個の set に行くので、同時には入りきらない。
type longSpec struct {
	name     string
	ls       []int
	salted   bool
	bankrand bool // bank を乱数で選び、その中で最古を追い出す（runWhy の bankrand と同じ乱数列）
}

type longStats struct {
	// [crowded][L_p]。入れない packet は L_p = 0
	packets, misses [2][maxLen + 1]uint64
	inserts, hits   [16][2][maxLen + 1]uint64
}

// crowdedRoutes は、上位 l bit が同じで l より長い経路が way 本より多い組について、上位 l bit の値を返す。
func crowdedRoutes(t *trace, l, way int) map[uint32]bool {
	seen := map[uint64]bool{}
	n := map[uint32]int{}
	for i, dst := range t.dst {
		if p := int(t.clen[i]); p > l {
			if k := routeKey(dst, p); !seen[k] {
				seen[k] = true
				n[dst>>(32-l)]++
			}
		}
	}
	out := map[uint32]bool{}
	for g, c := range n {
		if c > way {
			out[g] = true
		}
	}
	return out
}

func runLong(t *trace, capacity, way, l int, crowded map[uint32]bool, s longSpec) *longStats {
	nb := len(s.ls)
	w, nsets := way/nb, uint32(capacity/way)
	a := make([]line, capacity)
	st := &longStats{}
	rng := uint32(2463534242)
	var base [16]int
	for i, dst := range t.dst {
		now := uint32(i + 1)
		p := max(int(t.clen[i]), 0)
		g := 0
		if p > l && crowded[dst>>(32-l)] {
			g = 1
		}
		st.packets[g][p]++
		hit := false
		for b, bl := range s.ls {
			h := t.hash[bl][i]
			if s.salted {
				h = mix32(h + uint32(b+1)*0x9e3779b9)
			}
			base[b] = (b*int(nsets) + int(h&(nsets-1))) * w
			if hit {
				continue
			}
			if k := find(a[base[b]:base[b]+w], dst); k >= 0 {
				a[base[b]+k].ts = now
				st.hits[b][g][p]++
				hit = true
			}
		}
		if hit {
			continue
		}
		st.misses[g][p]++
		if p == 0 {
			continue
		}
		best, bank := -1, 0
		if s.bankrand {
			rng ^= rng << 13
			rng ^= rng >> 17
			rng ^= rng << 5
			bank = int(uint64(rng) * uint64(nb) >> 32)
			best = base[bank] + oldest(a[base[bank]:base[bank]+w])
		} else {
			for b := range nb {
				if k := base[b] + oldest(a[base[b]:base[b]+w]); best < 0 || a[k].ts < a[best].ts {
					best, bank = k, b
				}
			}
		}
		a[best] = line{dst & maskOf(p), maskOf(p), now}
		st.inserts[bank][g][p]++
	}
	return st
}

func (s *longStats) total() (n uint64) {
	for g := range s.misses {
		for _, v := range s.misses[g] {
			n += v
		}
	}
	return
}

// writeLong は、-cause の CSV と同じ L_i を使い、ミス数がその CSV と合うことを確かめてから書く。
func writeLong(t *trace, name, refPath, path string, way, par int) error {
	refs, err := readKnockRef(refPath)
	if err != nil {
		return err
	}
	type job struct {
		c, l int
		spec longSpec
		st   *longStats
	}
	var caps []int
	for c := range refs {
		caps = append(caps, c)
	}
	slices.Sort(caps)
	crowded := map[int]map[uint32]bool{} // L_i ごと
	var js []*job
	for _, c := range caps {
		r := refs[c]
		l := r.vpc[0]
		if crowded[l] == nil {
			crowded[l] = crowdedRoutes(t, l, way)
		}
		for _, s := range []longSpec{
			{"vpc", []int{l}, false, false},
			{"hash-only", []int{l, l, l, l}, true, false},
			{"bank4", r.bank, false, false},
			{"no-long-same", noLong(r.bank, l), false, false},
			{"no-short-same", noShort(r.bank, l), false, false},
			{"bank4-bankrand", r.bank, false, true},
		} {
			js = append(js, &job{c: c, l: l, spec: s})
		}
	}
	sem := make(chan struct{}, par)
	var wg sync.WaitGroup
	for _, j := range js {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			j.st = runLong(t, j.c, way, j.l, crowded[j.l], j.spec)
			<-sem
		}()
	}
	wg.Wait()
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	fmt.Fprintln(w, "trace,capacity,config,L,kind,bank,crowded,p,value")
	for _, j := range js {
		want := map[string]uint64{"vpc": refs[j.c].missVPC, "hash-only": refs[j.c].missHash, "bank4": refs[j.c].miss4b}
		if n, ok := want[j.spec.name]; ok && n != j.st.total() {
			return fmt.Errorf("%s %d %s: 前の run とミス数が合わない（%d、前は %d）", name, j.c, j.spec.name, j.st.total(), n)
		}
		put := func(kind string, bank int, v [2][maxLen + 1]uint64) {
			for g := range v {
				for p, n := range v[g] {
					if n > 0 {
						fmt.Fprintf(w, "%s,%d,%s,%s,%s,%d,%d,%d,%d\n", name, j.c, j.spec.name, joinInts(j.spec.ls), kind, bank, g, p, n)
					}
				}
			}
		}
		put("packets", 0, j.st.packets)
		put("misses", 0, j.st.misses)
		for b := range j.spec.ls {
			put("inserts", b+1, j.st.inserts[b])
			put("hits", b+1, j.st.hits[b])
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Close()
}
