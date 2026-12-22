package main

import (
	"bufio"
	"fmt"
	"os"
	"sync"
)

// MPC（固定長の cache を長さごとに 1 個ずつ並べ、並列に引く）の 1 層ぶんの hit 数。
//
// 長さ p の経路は、p 以上で最も短い層 l に、/l に展開して入る。leaf は入れ子にならないので、同じ /l の packet は
// すべて同じ層に行く。つまり層どうしは互いに影響せず、「1 つ短い層 lo と自分の l」だけで hit 数が決まる。
// (lo, l) ごとに 1 回ずつ測っておけば、どの層の組の hit 数も和で求まる。
type layerResult struct {
	packets uint64 // lo < p <= l の packet 数
	result
}

// h は maskedHash(t, l)。
func runLayer(t *trace, h []uint32, size, way, trainN, lo, l int) layerResult {
	nsets := uint32(size / way)
	a := make([]line, size)
	c := counter{trainN: trainN}
	var n uint64
	m := maskOf(l)
	for i, dst := range t.dst {
		if p := int(t.clen[i]); p <= lo || p > l {
			continue
		}
		n++
		base := int(h[i]&(nsets-1)) * way
		set := a[base : base+way]
		now := uint32(i + 1)
		if k := find(set, dst); k >= 0 {
			set[k].ts = now
			c.hit(i)
			continue
		}
		set[oldest(set)] = line{dst & m, m, now}
	}
	return layerResult{n, c.result}
}

// writeLayers は 4 個の MPC（総 entry 数の 1/4 ずつ）の層について、(lo, l) のすべての組の hit 数を CSV に書く。
// 本体と照合するため、/24+/18（1/2 ずつ、16-way）の 2 層も足す。
// lo = 0 は一番短い層。l < lMin の層は使わない（VPC の L の下限と同じ）。
func writeLayers(t *trace, name, out string, caps, ways []int, trainN, par int) error {
	type key struct{ capacity, share, way, lo, l int }
	var ks []key
	for _, c := range caps {
		ks = append(ks, key{c, 2, 16, 0, 18}, key{c, 2, 16, 18, maxLen})
		for _, w := range ways {
			for l := lMin; l <= maxLen; l++ {
				ks = append(ks, key{c, 4, w, 0, l})
				for lo := lMin; lo < l; lo++ {
					ks = append(ks, key{c, 4, w, lo, l})
				}
			}
		}
	}
	hs := make([][]uint32, maxLen+1)
	for l := lMin; l <= maxLen; l++ {
		hs[l] = maskedHash(t, l)
	}
	res := make([]layerResult, len(ks))
	var wg sync.WaitGroup
	sem := make(chan struct{}, par)
	for i, k := range ks {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			res[i] = runLayer(t, hs[k.l], k.capacity/k.share, k.way, trainN, k.lo, k.l)
			<-sem
		}()
	}
	wg.Wait()
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	fmt.Fprintln(w, "trace,capacity,share,way,lo,l,trace_packets,layer_packets,hits,train_hits")
	for i, k := range ks {
		r := res[i]
		fmt.Fprintf(w, "%s,%d,%d,%d,%d,%d,%d,%d,%d,%d\n", name, k.capacity, k.share, k.way, k.lo, k.l,
			len(t.dst), r.packets, r.hits, r.train)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Close()
}

// maskedHash は本体の MPC（n_way_set_associative_lru_cache1tupleNbit.go）と同じ CRC32 の入力を使う。
// VPC の t.hash は上位 l bit を右に詰めた値、MPC は下位を 0 にした宛先 IP そのもの。
func maskedHash(t *trace, l int) []uint32 {
	h := make([]uint32, len(t.dst))
	for i, d := range t.dst {
		h[i] = crcPrefix(d&maskOf(l), 32)
	}
	return h
}
