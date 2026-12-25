package main

import "testing"

// 比較に使ってきた実装（runBanks の any・t4x1）とミス数が一致し、内訳の合計が合う。
func TestClockMatchesExisting(t *testing.T) {
	tr := mixed()
	next := tr.nextUses()
	n := uint64(len(tr.dst))
	const c = 1024
	ls := []int{12, 16, 18, 22}
	for _, x := range []struct {
		period, bits int
		policy       string
	}{{0, 32, "any"}, {c / 16, 4, "t4x1"}, {c / 4, 2, "t2x1"}} {
		r := runClock(tr, next, c, 16, clockSpec{"", ls, x.period, x.bits})
		if want := n - runBanks(tr, c, 16, 0, ls, x.policy).hits; r.misses != want {
			t.Errorf("%s: ミス %d、期待 %d", x.policy, r.misses, want)
		}
		if r.better+r.worse+r.never != r.differ || sum(r.oldAge[:]) != r.full || sum(r.hitAge[:]) != n-r.misses {
			t.Errorf("%s: 内訳の合計が合わない %+v", x.policy, r)
		}
		if x.period == 0 && r.differ != 0 {
			t.Errorf("LRU は最古を追い出す: %d", r.differ)
		}
		if q := runClock(tr, nil, c, 16, clockSpec{"", ls, x.period, x.bits}); q.misses != r.misses {
			t.Errorf("%s: 測定の有無でミス数が変わる", x.policy)
		}
	}
}

// 32 bit で 1 ミスごとに進む時計は一周しないので、最古との差は必ず 1 目盛り未満（= 0 回）。
func TestFineClockOnlyTiesWithinOneMiss(t *testing.T) {
	tr := mixed()
	r := runClock(tr, tr.nextUses(), 1024, 16, clockSpec{"", []int{12, 16, 18, 22}, 1, 32})
	if r.gapSum != 0 || r.gapOver != 0 || r.wrapped != 0 {
		t.Errorf("%+v", r)
	}
}

func TestNextUses(t *testing.T) {
	const x, y = 10<<24 | 1<<8, 10<<24 | 2<<8
	got := mk([2]uint32{x, 24}, [2]uint32{y, 24}, [2]uint32{x | 7, 24}).nextUses()
	if got[0] != 2 || got[1] != ^uint32(0) || got[2] != ^uint32(0) {
		t.Errorf("%v", got)
	}
}

func TestClockBin(t *testing.T) {
	for _, x := range [][2]uint32{{0, 0}, {9, 0}, {10, 1}, {20, 2}, {159, 4}, {160, 5}, {640, 7}, {99999, 7}} {
		if g := clockBin(x[0], 10); g != int(x[1]) {
			t.Errorf("clockBin(%d) = %d", x[0], g)
		}
	}
}
