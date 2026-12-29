package main

import (
	"bufio"
	"fmt"
	"os"
	"slices"
	"sync"
)

// repeat4 は 4 bank の L を、同じ L の bank を 4 個ずつ持つ 16 bank（1-way）に広げる。
func repeat4(ls []int) []int {
	var out []int
	for _, l := range ls {
		out = append(out, l, l, l, l)
	}
	return out
}

// writeBank16 は、L_i の種類（1・4・16 種）、hash（同じ L の way で同じか違うか）、追い出し方（LRU・乱数）を分けて比べる（#169）。
// 総 entry 数と合計 16 way はどれも同じ。L は構成ごとに先頭 trainN packet のミスで選ぶ。
// 名前は「L の種類 x 同じ L の way 数」。same は同じ L の way が同じ hash（set associative）、skew は way ごとに違う hash（1-way × 16 bank）。
func writeBank16(t *trace, name, path string, caps []int, way, trainN, par int) error {
	head := t.first(trainN)
	var one, one16, win16 [][]int
	for l := lMin; l <= maxLen; l++ {
		one = append(one, []int{l, l, l, l})
		one16 = append(one16, repeat4([]int{l, l, l, l}))
	}
	four := subsets([]int{8, 10, 12, 14, 16, 18, 20, 22, 24}, 4)
	var four16 [][]int
	for _, ls := range four {
		four16 = append(four16, repeat4(ls))
	}
	for s := 1; s+15 <= maxLen; s++ {
		var v []int
		for l := s; l < s+16; l++ {
			v = append(v, l)
		}
		win16 = append(win16, v)
	}
	configs := []struct {
		name   string
		cands  [][]int
		salted bool
		policy string
	}{
		{"1x16-same-lru", one, false, "lru"}, // 今の VPC
		{"1x16-same-rand", one, false, "wayrand"},
		{"1x16-skew-lru", one16, true, "lru"},
		{"1x16-skew-rand", one16, true, "wayrand"},
		{"4x4-same-lru", four, false, "lru"}, // bank 共有方式
		{"4x4-same-rand", four, false, "wayrand"},
		{"4x4-skew-lru", four16, true, "lru"},
		{"4x4-skew-rand", four16, true, "wayrand"},
		{"16x1-lru", win16, false, "lru"},
		{"16x1-rand", win16, false, "wayrand"},
		{"4x4-bankrand", four, false, "bankrand"},          // これまでの anyrand
		{"4x4-bankrand-free", four, false, "bankrandfree"}, // 空きを先に埋める
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	fmt.Fprintln(w, "trace,capacity,config,L,packets,misses,nostore,cold,dup")
	each := func(n int, fn func(int)) {
		sem := make(chan struct{}, par)
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				fn(i)
				<-sem
			}()
		}
		wg.Wait()
	}
	for _, c := range caps {
		specs := make([]whySpec, len(configs))
		for k, g := range configs {
			miss := make([]uint64, len(g.cands))
			each(len(miss), func(i int) { miss[i] = runWhy(head, c, way, whySpec{"", g.cands[i], g.salted, g.policy}).misses })
			specs[k] = whySpec{g.name, g.cands[slices.Index(miss, slices.Min(miss))], g.salted, g.policy}
		}
		res := make([]whyStats, len(specs))
		each(len(specs), func(i int) { res[i] = runWhy(t, c, way, specs[i]) })
		for i, s := range specs {
			r := res[i]
			fmt.Fprintf(w, "%s,%d,%s,L=%s,%d,%d,%d,%d,%d\n", name, c, s.name, joinInts(slices.Compact(slices.Clone(s.ls))),
				len(t.dst), r.misses, r.nostore, r.cold, r.dup)
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Close()
}
