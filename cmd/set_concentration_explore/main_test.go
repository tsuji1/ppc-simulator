package main

import (
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

func mk(pkts ...[2]uint32) *trace {
	t := &trace{}
	for _, p := range pkts {
		t.add(p[0], int(int32(p[1])))
	}
	t.prepare()
	return t
}

// leafOf は入れ子にならない leaf 長を宛先から決める（/8 ごとに長さが決まる。/27 は入れない）。
func leafOf(dst uint32) int { return []int{8, 11, 16, 20, 24, 24, 22, 27}[dst>>24&7] }

func randomTrace(n int) *trace {
	r := rand.New(rand.NewSource(1))
	t := &trace{}
	for i := 0; i < n; i++ {
		d := uint32(r.Intn(16))<<24 | uint32(r.Intn(6))<<14 | uint32(r.Intn(40))<<8 | uint32(r.Intn(256))
		t.add(d, leafOf(d))
	}
	t.prepare()
	return t
}

// refLRU は set を並び替えリストで持つ素朴な参照実装。
func refLRU(t *trace, capacity, way, l int) uint64 {
	type e struct {
		net uint32
		p   int
	}
	sets := map[uint32][]e{}
	var hits uint64
	for i, d := range t.dst {
		s := crcPrefix(d, l) % uint32(capacity/way)
		at := -1
		for k, x := range sets[s] {
			if d>>(32-x.p) == x.net {
				at = k
			}
		}
		var x e
		if at >= 0 {
			hits++
			x = sets[s][at]
			sets[s] = append(sets[s][:at:at], sets[s][at+1:]...)
		} else if p := int(t.clen[i]); p > 0 {
			x = e{d >> (32 - p), p}
		} else {
			continue
		}
		sets[s] = append([]e{x}, sets[s]...)
		if len(sets[s]) > way {
			sets[s] = sets[s][:way]
		}
	}
	return hits
}

func TestSingleAndOneBankMatchReference(t *testing.T) {
	tr := randomTrace(50000)
	for _, l := range []int{8, 14, 18, 24} {
		want := refLRU(tr, 256, 16, l)
		a := runSingle(tr, 256, 16, 1000, single{lenOf: func(int) int { return l }})
		b := runBanks(tr, 256, 16, 1000, []int{l}, "lru")
		if want == 0 || a.hits != want || b.hits != want || a.train != b.train {
			t.Errorf("L=%d: single %d bank %d ref %d", l, a.hits, b.hits, want)
		}
	}
}

func TestFAMatchesOneSet(t *testing.T) {
	tr := randomTrace(20000)
	// set が 1 つなら fully associative と同じ
	if a, b := runFA(tr, 64, 0).hits, refLRU(tr, 64, 64, 8); a != b || a == 0 {
		t.Errorf("fa %d ref %d", a, b)
	}
}

// concentrated は同じ /16 の下の /24 を 32 個、繰り返し引く（セット集中だけが起きる）。
func concentrated(rounds int) *trace {
	var p [][2]uint32
	for r := 0; r < rounds; r++ {
		for i := uint32(0); i < 32; i++ {
			p = append(p, [2]uint32{10<<24 | 1<<16 | i<<8, 24})
		}
	}
	return mk(p...)
}

// 8 bank（2-way）・16 bank（1-way）でも、同じ /16 の下の /24 は長い L の bank に散って hit する。
func TestManyBanks(t *testing.T) {
	tr := concentrated(200)
	n := uint64(len(tr.dst))
	for _, ls := range [][]int{{10, 12, 14, 16, 18, 20, 22, 24}, {9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24}} {
		for _, pol := range []string{"any", "t4x1"} {
			if h := runBanks(tr, 4096, 16, 0, ls, pol).hits; h < n*95/100 {
				t.Errorf("%d bank %s: %d / %d", len(ls), pol, h, n)
			}
		}
	}
}

func TestConcentrationIsRemoved(t *testing.T) {
	tr := concentrated(200)
	n := uint64(len(tr.dst))
	if h := runSingle(tr, 4096, 16, 0, single{lenOf: func(int) int { return 16 }}).hits; h != 0 {
		t.Errorf("vpc /16 は全部ミスのはず: %d", h)
	}
	if h := runBanks(tr, 4096, 16, 0, []int{16, 24}, "lru").hits; h < n*95/100 {
		t.Errorf("bank2: %d / %d", h, n)
	}
	a := newAdapt(12, 4, 16)
	h := runSingle(tr, 4096, 16, 0, single{
		lenOf:  func(i int) int { return int(a.l[tr.dst[i]>>20]) },
		onMiss: func(i, l int, v line) { a.update(tr.dst[i], int(tr.clen[i]), l, v) },
	}).hits
	if h < n*90/100 {
		t.Errorf("adapt: %d / %d", h, n)
	}
	if l := a.l[tr.dst[0]>>20]; l <= 16 {
		t.Errorf("L が伸びていない: %d", l)
	}
}

// 1 つの /10 の下を広く引く。L_b <= p の bank に入れれば 1 回しかミスしない。
func TestShortEntryIsNotDuplicated(t *testing.T) {
	var p [][2]uint32
	for i := uint32(0); i < 1000; i++ {
		p = append(p, [2]uint32{10<<24 | i<<12, 10})
	}
	tr := mk(p...)
	for _, pol := range []string{"lru", "rr", "deep"} {
		if r := runBanks(tr, 4096, 16, 0, []int{10, 20}, pol); r.hits != 999 || r.short != 0 {
			t.Errorf("%s: hits %d short %d", pol, r.hits, r.short)
		}
	}
	if h := runSingle(tr, 4096, 16, 0, single{lenOf: func(int) int { return 20 }}).hits; h > 900 {
		t.Errorf("vpc /20 は重複格納でミスが増えるはず: %d", h)
	}
	a := newAdapt(10, 2, 18)
	for i := 0; i < 40; i++ {
		a.update(p[0][0], 10, int(a.l[40]), line{})
	}
	if a.l[40] != 10 {
		t.Errorf("L が /10 まで縮んで止まるはず: %d", a.l[40])
	}
}

// 同じ /12 の下の /16 が 12 個。制限ありだと /12 の bank の 1 set（8 way）にしか入らず、順に引くと全部ミスする。
func TestAnyLetsShortEntryUseAllBanks(t *testing.T) {
	var p [][2]uint32
	for r := 0; r < 100; r++ {
		for i := uint32(0); i < 12; i++ {
			p = append(p, [2]uint32{10<<24 | i<<16, 16})
		}
	}
	tr := mk(p...)
	if r := runBanks(tr, 4096, 16, 0, []int{12, 22}, "lru"); r.hits != 0 {
		t.Errorf("制限あり: %d", r.hits)
	}
	for _, pol := range []string{"any", "anyrr"} {
		if r := runBanks(tr, 4096, 16, 0, []int{12, 22}, pol); r.hits < 1150 {
			t.Errorf("%s: %d", pol, r.hits)
		}
	}
}

// 1 つの /10 を /20 の bank だけに入れると、初回以外のミスはすべて重複格納になる。
func TestDuplicateCounters(t *testing.T) {
	var p [][2]uint32
	for i := uint32(0); i < 1000; i++ {
		p = append(p, [2]uint32{10<<24 | i<<12, 10})
	}
	r := runBanks(mk(p...), 65536, 16, 0, []int{20}, "any")
	miss := 1000 - r.hits
	if miss < 2 || r.dupInserts != miss-1 || r.lines != miss || r.dups != miss-1 {
		t.Errorf("miss %d %+v", miss, r)
	}
}

func TestVictimBufferHoldsOverflow(t *testing.T) {
	tr := concentrated(50)
	h := runSingle(tr, 4096, 16, 0, single{lenOf: func(int) int { return 16 }, victim: 64}).hits
	if h != uint64(len(tr.dst))-32 {
		t.Errorf("初回以外は全部 hit のはず: %d / %d", h, len(tr.dst))
	}
}

func TestUncacheableNeverInserted(t *testing.T) {
	tr := mk([2]uint32{1 << 24, 27}, [2]uint32{1 << 24, 27}, [2]uint32{2 << 24, ^uint32(0)}, [2]uint32{2 << 24, ^uint32(0)})
	if h := runBanks(tr, 4096, 16, 0, []int{8, 16}, "lru").hits + runFA(tr, 64, 0).hits; h != 0 {
		t.Errorf("hits %d", h)
	}
}

func TestReadPacked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x")
	b := make([]byte, 128)
	b[0] = 0xf3
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	tab, err := readPacked(path, 8)
	if err != nil || tab[0] != 12 || tab[1] != 24 || tab[2] != 9 {
		t.Errorf("%v %v", tab, err)
	}
	if _, err := readPacked(path, 10); err == nil {
		t.Error("大きさ違いを通した")
	}
}

// p に近い bank の選び方。
func TestNearestBank(t *testing.T) {
	ls := []int{12, 16, 18, 22}
	for _, c := range []struct{ p, long, short, first, end int }{
		{1, 0, 0, 0, 2}, {13, 0, 0, 0, 2}, {14, 1, 0, 0, 2}, {16, 1, 1, 1, 3}, {17, 2, 1, 1, 3},
		{18, 2, 2, 1, 3}, {20, 3, 2, 2, 4}, {21, 3, 3, 2, 4}, {24, 3, 3, 2, 4},
	} {
		first, end := nearestTwo(ls, c.p)
		if a, b := nearestBank(ls, c.p, true), nearestBank(ls, c.p, false); a != c.long || b != c.short || first != c.first || end != c.end {
			t.Errorf("/%d: long %d short %d two [%d,%d)", c.p, a, b, first, end)
		}
	}
}

// 全部 /24 なら、近い bank への固定は deep と同じで、挿入は 1 bank に偏る。2 bank では near2 が any と同じ。
func TestNearPolicies(t *testing.T) {
	tr := &trace{}
	for i := uint32(0); i < 20000; i++ {
		tr.add((i*2654435761)>>12<<8, 24)
	}
	tr.prepare()
	deep := runBanks(tr, 4096, 16, 0, []int{12, 16, 18, 22}, "deep")
	for _, pol := range []string{"nearlong", "nearshort"} {
		if r := runBanks(tr, 4096, 16, 0, []int{12, 16, 18, 22}, pol); r != deep || r.topInserts != 20000-r.hits || r.lines > 1024 {
			t.Errorf("%s: %+v deep %+v", pol, r, deep)
		}
	}
	rt := randomTrace(20000)
	if a, b := runBanks(rt, 1024, 16, 0, []int{12, 20}, "near2"), runBanks(rt, 1024, 16, 0, []int{12, 20}, "any"); a != b {
		t.Errorf("near2 %+v any %+v", a, b)
	}
}
