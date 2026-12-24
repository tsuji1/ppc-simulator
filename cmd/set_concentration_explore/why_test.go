package main

import "testing"

// 同じ /12 の下の 40 本の /24 と、広く散る 1 回きりの経路を混ぜる
func mixed() *trace {
	var p [][2]uint32
	x := uint32(1)
	for i := uint32(0); i < 40000; i++ {
		x = x*1664525 + 1013904223
		p = append(p, [2]uint32{10<<24 | (i%40)<<8, 24}, [2]uint32{x | 1<<31, 16 + x>>8%9})
	}
	return mk(p...)
}

func sum(v []uint64) (s uint64) {
	for _, x := range v {
		s += x
	}
	return
}

// 比較に使ってきた実装（runSingle・runBanks）とミス数が一致し、内訳の合計がミス数になる。
func TestWhyMatchesExisting(t *testing.T) {
	tr := mixed()
	n := uint64(len(tr.dst))
	const c = 1024
	ls := []int{12, 16, 18, 22}
	for _, x := range []struct {
		s    whySpec
		want uint64
	}{
		{whySpec{"", []int{14, 14, 14, 14}, false, "lru"}, n - runSingle(tr, c, 16, 0, single{lenOf: func(int) int { return 14 }}).hits},
		{whySpec{"", ls, false, "lru"}, n - runBanks(tr, c, 16, 0, ls, "any").hits},
		{whySpec{"", ls, false, "bankrand"}, n - runBanks(tr, c, 16, 0, ls, "anyrand").hits},
	} {
		r := runWhy(tr, c, 16, x.s)
		if r.misses != x.want {
			t.Errorf("%+v: ミス %d、期待 %d", x.s, r.misses, x.want)
		}
		if got := r.nostore + r.cold + r.dup + sum(r.again[:]); got != r.misses {
			t.Errorf("%+v: 内訳の合計 %d、ミス %d", x.s, got, r.misses)
		}
		if sum(r.victim[:]) != r.full {
			t.Errorf("%+v: 追い出しの合計が合わない", x.s)
		}
		if x.s.policy == "lru" && r.early != 0 {
			t.Errorf("LRU では、もっと古い候補を残して追い出すことはない: %d", r.early)
		}
	}
}

// 同じ L なら hash を bank ごとに変えても、同じ /L の下の経路は必ずいっしょに衝突する。違う L なら離れる。
func TestSkewDoesNotSeparateSameInput(t *testing.T) {
	var p [][2]uint32
	for i := uint32(0); i < 40000; i++ {
		p = append(p, [2]uint32{10<<24 | (i%40)<<8, 24})
	}
	tr := mk(p...)
	if r := runWhy(tr, 1024, 16, whySpec{"", []int{12, 12, 12, 12}, true, "lru"}); r.misses != 40000 {
		t.Errorf("skew だけでは 40 本が 16 個を取り合い続けるはず: %d", r.misses)
	}
	if r := runWhy(tr, 1024, 16, whySpec{"", []int{12, 16, 18, 22}, false, "lru"}); r.misses > 4000 {
		t.Errorf("違う L なら収まるはず: %d", r.misses)
	}
}
