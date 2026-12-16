package main

import "testing"

func TestNewApprox(t *testing.T) {
	for _, p := range []string{"lru", "rr", "deep", "any", "anyrr", "rand", "anyrand"} {
		if newApprox(p, 4096) != nil {
			t.Errorf("%s は近似の方式ではない", p)
		}
	}
	if a := newApprox("t4x2", 4096); a == nil || a.mask != 15 || a.period != 512 || a.perBank {
		t.Errorf("t4x2: %+v", a)
	}
	if a := newApprox("h8x1", 4096); a == nil || a.mask != 255 || a.period != 16 || !a.perBank {
		t.Errorf("h8x1: %+v", a)
	}
}

func valid(n int) []line {
	a := make([]line, n)
	for i := range a {
		a[i] = line{uint32(i) << 8, maskOf(24), uint32(i + 1)}
	}
	return a
}

// 時計は mod 2^B なので、tick=1 のとき stamp 14 は 3 前、stamp 1 は 0 前。
func TestCoarseAgeWraps(t *testing.T) {
	ap := newApprox("t4x1", 16)
	copy(ap.stamp, []uint8{1, 0, 14, 15, 1, 1, 0, 0})
	ap.tick = 1
	if k := ap.pick(valid(16), []int{0, 4}, 4); k != 2 {
		t.Errorf("stamp 14 の entry を選ぶはず: %d", k)
	}
}

func TestClockAdvancesPerInsert(t *testing.T) {
	ap := newApprox("t2x1", 16) // 4 回の挿入で 1 進み、16 回で一周
	for i := range 16 {
		if int(ap.tick) != i/4 {
			t.Fatalf("%d 回目: tick %d", i, ap.tick)
		}
		ap.inserted(i)
	}
	if ap.tick != 0 {
		t.Errorf("一周して 0 に戻るはず: %d", ap.tick)
	}
}

func TestNRU(t *testing.T) {
	a := valid(8)
	ap := newApprox("nru", 8)
	for k := range 8 {
		ap.touch(k)
	}
	ap.stamp[5] = 0
	if k := ap.pick(a, []int{0, 4}, 4); k != 5 {
		t.Errorf("bit が 0 の entry を選ぶはず: %d", k)
	}
	ap.touch(5)
	ap.pick(a, []int{0, 4}, 4)
	for k, s := range ap.stamp {
		if s != 0 {
			t.Errorf("全部 1 なら候補を 0 に戻すはず: %d", k)
		}
	}
}

// perBank は各 bank の最古（位置 0 と 4）だけを比べる。
func TestPerBankUsesLRUWay(t *testing.T) {
	ap := newApprox("h4x1", 16)
	copy(ap.stamp, []uint8{3, 0, 3, 3, 2, 3, 3, 3})
	ap.tick = 3
	if k := ap.pick(valid(16), []int{0, 4}, 4); k != 4 {
		t.Errorf("bank 1 の最古を選ぶはず: %d", k)
	}
}

func TestInvalidFirst(t *testing.T) {
	a := valid(8)
	a[6] = line{}
	for _, p := range []string{"t4x1", "h4x1", "nru", "nrulru"} {
		if k := newApprox(p, 8).pick(a, []int{0, 4}, 4); k != 6 {
			t.Errorf("%s: invalid を選ぶはず: %d", p, k)
		}
	}
}

// 使い続ける 8 個と、1 回しか来ない流れを混ぜる。古さが分かる方式なら、使い続ける entry は残る。
func TestApproxKeepsHotEntries(t *testing.T) {
	var p [][2]uint32
	for i := uint32(0); i < 20000; i++ {
		p = append(p, [2]uint32{10<<24 | (i%8)<<8, 24}, [2]uint32{20<<24 + i<<8, 24})
	}
	tr := mk(p...)
	for _, pol := range []string{"any", "t4x1", "t8x2", "h2x2", "nru", "nrulru"} {
		if h := runBanks(tr, 256, 16, 0, []int{12, 16, 18, 22}, pol).hits; h < 19000 {
			t.Errorf("%s: %d", pol, h)
		}
	}
}
