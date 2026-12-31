package main

import "testing"

func hitCount(h []bool) (n uint64) {
	for _, x := range h {
		if x {
			n++
		}
	}
	return
}

func causeOf(t *trace, c, l int, others ...[]bool) causeStats {
	fa := make([]bool, len(t.dst))
	faEach(t, c, func(i int) { fa[i] = true })
	return runCause(t, c, 16, l, fa, others)
}

// これまでの実装とミス数が一致し、原因ごとの数の合計がミス数になる。
func TestCauseMatchesWhy(t *testing.T) {
	for _, tr := range []*trace{mixed(), randomTrace(40000)} {
		n := uint64(len(tr.dst))
		const c = 1024
		ls, one := []int{12, 16, 18, 22}, []int{14, 14, 14, 14}
		bank, skew := bankHits(tr, c, 16, ls, false), bankHits(tr, c, 16, one, true)
		if got, want := n-hitCount(bank), runWhy(tr, c, 16, whySpec{"", ls, false, "lru"}).misses; got != want {
			t.Errorf("bank4: ミス %d、期待 %d", got, want)
		}
		if got, want := n-hitCount(skew), runWhy(tr, c, 16, whySpec{"", one, true, "lru"}).misses; got != want {
			t.Errorf("skew: ミス %d、期待 %d", got, want)
		}
		w := runWhy(tr, c, 16, whySpec{"", one, false, "lru"})
		s := causeOf(tr, c, 14, skew, bank)
		var total, cold, dup, hits, bankMiss uint64
		for m := range s.count {
			for hb, v := range s.count[m] {
				total += v
				if m&cCold != 0 {
					cold += v
				}
				if m&cDup != 0 {
					dup += v
				}
				if hb&2 == 0 {
					bankMiss += v
				}
			}
		}
		for hb, v := range s.onHit {
			hits += v
			if hb&2 == 0 {
				bankMiss += v
			}
		}
		if s.misses != w.misses || total != w.misses || cold != w.cold || dup != w.dup || hits != n-w.misses {
			t.Errorf("ミス %d 合計 %d 初回 %d 重複 %d hit %d、期待 %d %d %d", s.misses, total, cold, dup, hits, w.misses, w.cold, w.dup)
		}
		if bankMiss != n-hitCount(bank) {
			t.Errorf("突き合わせた bank4 のミス %d、期待 %d", bankMiss, n-hitCount(bank))
		}
	}
}

// 正解が分かる 3 つの入力で、原因が正しく付く。
func TestCauseLabels(t *testing.T) {
	const c = 1024 // 64 set
	only := func(s causeStats, bit int) (n, all uint64) {
		for m := range s.count {
			if m&(cCold|cNostore) != 0 {
				continue
			}
			for _, v := range s.count[m] {
				all += v
				if m&bit != 0 {
					n += v
				}
			}
		}
		return
	}
	// 1. 同じ /12 の下の /24 が 40 本：全部、同一入力衝突
	var p [][2]uint32
	for i := uint32(0); i < 4000; i++ {
		p = append(p, [2]uint32{10<<24 | (i%40)<<8, 24})
	}
	if n, all := only(causeOf(mk(p...), c, 12), cSame); n != 3960 || all != 3960 {
		t.Errorf("同一入力衝突 %d / %d、期待 3960", n, all)
	}
	// 2. 1 本の /16 に、上位 22 bit が違う宛先が来る：全部、重複格納。ミスは、使われる set の数 − 初回の 1
	p = nil
	sets := map[uint32]bool{}
	for i := uint32(0); i < 64; i++ {
		p = append(p, [2]uint32{20<<24 | i<<10, 16})
		sets[crcPrefix(20<<24|i<<10, 22)&63] = true
	}
	if n, all := only(causeOf(mk(p...), c, 22), cDup); n != all || int(all) != len(sets)-1 || all == 0 {
		t.Errorf("重複格納 %d / %d、期待 %d", n, all, len(sets)-1)
	}
	// 3. 上位 16 bit が全部違うのに、CRC がたまたま同じ set になる /16 が 17 本：別の入力の衝突
	p = nil
	for x := uint32(0); len(p) < 17; x++ {
		if crcPrefix(x<<16, 16)&63 == 5 {
			p = append(p, [2]uint32{x << 16, 16})
		}
	}
	for range 5 {
		p = append(p, p[:17]...)
	}
	s := causeOf(mk(p...), c, 16)
	if n, all := only(s, cSame|cDup|cFirst|cFA); n != 0 || all != 85 {
		t.Errorf("別の入力の衝突のはず: ほかの原因 %d / %d", n, all)
	}
	if s.younger[0][0] != 85 {
		t.Errorf("残った entry に同じ入力はないはず: %v", s.younger)
	}
}
