package main

import (
	"slices"
	"testing"
)

// refMPC は層を全部持ち、packet ごとに全層を引く素朴な参照実装。
func refMPC(t *trace, size, way int, ls []int) uint64 {
	type key struct {
		layer int
		set   uint32
	}
	sets := map[key][]uint32{} // /l の値（新しい順）
	var hits uint64
	for i, d := range t.dst {
		at := func(b int) key { return key{b, crcPrefix(d&maskOf(ls[b]), 32) % uint32(size/way)} }
		hit := false
		for b, l := range ls {
			k := at(b)
			if j := slices.Index(sets[k], d>>(32-l)); j >= 0 {
				sets[k] = slices.Insert(slices.Delete(sets[k], j, j+1), 0, d>>(32-l))
				hit = true
				break
			}
		}
		if hit {
			hits++
			continue
		}
		p := int(t.clen[i])
		for b, l := range ls {
			if p > 0 && p <= l {
				k := at(b)
				sets[k] = slices.Insert(sets[k], 0, d>>(32-l))
				if len(sets[k]) > way {
					sets[k] = sets[k][:way]
				}
				break
			}
		}
	}
	return hits
}

func TestLayersSumToMPC(t *testing.T) {
	tr := randomTrace(50000)
	for _, ls := range [][]int{{18, 24}, {12, 16, 20, 24}, {8, 11, 22, 24}} {
		var got uint64
		lo := 0
		for _, l := range ls {
			got += runLayer(tr, maskedHash(tr, l), 64, 4, 0, lo, l).hits
			lo = l
		}
		if want := refMPC(tr, 64, 4, ls); got != want || got == 0 {
			t.Errorf("%v: 層ごとの和 %d、参照 %d", ls, got, want)
		}
	}
}
