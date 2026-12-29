package main

import "testing"

// 同じ L の way が同じ hash なら、4-way × 4 bank でも 1-way × 16 bank でも LRU のミス数は同じ。
func TestBank16SameHashEqualsFourBanks(t *testing.T) {
	tr := randomTrace(40000)
	ls := []int{12, 16, 18, 22}
	a := runWhy(tr, 1024, 16, whySpec{"", ls, false, "lru"}).misses
	b := runWhy(tr, 1024, 16, whySpec{"", repeat4(ls), false, "lru"}).misses
	if a != b || a == 0 {
		t.Errorf("4 bank %d、16 bank %d", a, b)
	}
}

// 総 entry 数より十分少ない経路なら、空きを先に埋める方式は初回しかミスしない。埋めない方式は使っている entry を追い出す。
func TestBankRandFreeFillsEmptyFirst(t *testing.T) {
	var p [][2]uint32
	for r := 0; r < 200; r++ {
		for i := uint32(0); i < 12; i++ { // 同じ /18 の下の 12 本。bank ごとの set は 4 way しかない
			p = append(p, [2]uint32{10<<24 | i<<8, 24})
		}
	}
	tr := mk(p...)
	ls := []int{8, 10, 12, 14}
	if r := runWhy(tr, 4096, 16, whySpec{"", ls, false, "bankrandfree"}); r.misses != 12 || r.full != 0 {
		t.Errorf("空きを先に埋める: ミス %d、追い出し %d", r.misses, r.full)
	}
	if r := runWhy(tr, 4096, 16, whySpec{"", ls, false, "bankrand"}); r.full == 0 {
		t.Error("埋めない方式では追い出しが起きるはず")
	}
}
