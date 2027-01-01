package main

import "testing"

// 長さごと・bank ごとの数は、これまでの実装（bankHits・runWhy）と合う。
func TestLongMatchesOthers(t *testing.T) {
	tr := randomTrace(40000)
	const c, l = 1024, 16
	ls := []int{12, 16, 18, 22}
	for _, s := range []longSpec{
		{"vpc", []int{l}, false, false},
		{"hash-only", []int{l, l, l, l}, true, false},
		{"bank4", ls, false, false},
		{"bank4-bankrand", ls, false, true},
	} {
		st := runLong(tr, c, 16, l, crowdedRoutes(tr, l, 16), s)
		policy := "lru"
		if s.bankrand {
			policy = "bankrand"
		} else if want := uint64(len(tr.dst)) - countTrue(bankHits(tr, c, 16, s.ls, s.salted)); st.total() != want {
			t.Errorf("%s: ミス %d、bankHits は %d", s.name, st.total(), want)
		}
		why := runWhy(tr, c, 16, whySpec{"", s.ls, s.salted, policy})
		if why.misses != st.total() {
			t.Errorf("%s: ミス %d、runWhy は %d", s.name, st.total(), why.misses)
		}
		for b := range s.ls {
			for p := 1; p <= maxLen; p++ {
				if h := st.hits[b][0][p] + st.hits[b][1][p]; h != why.hits[b][p] {
					t.Errorf("%s bank %d /%d: hit %d、runWhy は %d", s.name, b, p, h, why.hits[b][p])
				}
				if n := st.inserts[b][0][p] + st.inserts[b][1][p]; n != why.inserts[b][p] {
					t.Errorf("%s bank %d /%d: 挿入 %d、runWhy は %d", s.name, b, p, n, why.inserts[b][p])
				}
			}
		}
	}
}

// 同じ /16 の下に /24 が 17 本あれば crowded、16 本なら違う。/16 以下の経路は数えない。
func TestCrowdedRoutes(t *testing.T) {
	var p [][2]uint32
	for i := uint32(0); i < 17; i++ {
		p = append(p, [2]uint32{10<<24 | i<<8, 24}, [2]uint32{10<<24 | i<<8 | 1, 24})
	}
	for i := uint32(0); i < 16; i++ {
		p = append(p, [2]uint32{20<<24 | i<<8, 24})
	}
	p = append(p, [2]uint32{30 << 24, 16})
	got := crowdedRoutes(mk(p...), 16, 16)
	if len(got) != 1 || !got[10<<8] {
		t.Errorf("%v", got)
	}
}
