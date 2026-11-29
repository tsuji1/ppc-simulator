package main

import (
	"bytes"
	"encoding/binary"
	"math/rand"
	"testing"
)

func ip(a, b, c, d byte) uint32 { return uint32(a)<<24 | uint32(b)<<16 | uint32(c)<<8 | uint32(d) }

func mkTrace(dsts []uint32, lens []int) *trace {
	t := &trace{}
	for i, d := range dsts {
		t.append(d, lens[i])
	}
	return t
}

func sumMiss(r *result) uint64 {
	var s uint64
	for g := range r.Miss {
		for c := range r.Miss[g] {
			s += r.Miss[g][c]
		}
	}
	return s
}

// オーバーマッチ: L=18 で /16 の entry は 4 つの /18 に対応する 4 set に重複して入る。
func TestOverMatchDuplicates(t *testing.T) {
	var dsts []uint32
	var lens []int
	for r := 0; r < 3; r++ {
		for _, c := range []byte{0, 64, 128, 192} {
			dsts = append(dsts, ip(10, 0, c, 1))
			lens = append(lens, 16)
		}
	}
	tr := mkTrace(dsts, lens)
	fa := faHits(tr, 4096)
	vpc := run(tr, 4096, 8, 18, "vpc", fa, len(dsts), 0)
	if got := vpc.Miss[0][0]; got != 1 {
		t.Fatalf("first miss = %d, want 1", got)
	}
	if got := vpc.Miss[0][2]; got != 3 {
		t.Fatalf("dup_first miss = %d, want 3", got)
	}
	if got := sumMiss(vpc); got != 4 || vpc.Hits != uint64(len(dsts)-4) {
		t.Fatalf("misses = %d hits = %d", got, vpc.Hits)
	}
	if vpc.DupShare != 0.75 {
		t.Fatalf("dup share = %v, want 0.75", vpc.DupShare)
	}
	for _, v := range []string{"no-over", "ideal"} {
		r := run(tr, 4096, 8, 18, v, fa, len(dsts), 0)
		if sumMiss(r) != 1 || r.DupShare != 0 {
			t.Fatalf("%s: misses = %d dup = %v, want 1 and 0", v, sumMiss(r), r.DupShare)
		}
	}
	// no-under は p < L では L のまま（オーバーマッチは残る）
	if r := run(tr, 4096, 8, 18, "no-under", fa, 0, 0); sumMiss(r) != 4 {
		t.Fatalf("no-under misses = %d, want 4", sumMiss(r))
	}
}

// アンダーマッチ: 同じ /18 の中の /24 が 9 個あると、8-way の 1 set を取り合って毎回ミスする。
func TestUnderMatchConflicts(t *testing.T) {
	var dsts []uint32
	var lens []int
	for r := 0; r < 10; r++ {
		for c := byte(0); c < 9; c++ {
			dsts = append(dsts, ip(172, 16, c, 1))
			lens = append(lens, 24)
		}
	}
	tr := mkTrace(dsts, lens)
	fa := faHits(tr, 4096)
	vpc := run(tr, 4096, 8, 18, "vpc", fa, 0, len(dsts))
	if vpc.Hits != 0 {
		t.Fatalf("vpc hits = %d, want 0", vpc.Hits)
	}
	if vpc.Miss[2][0] != 9 || vpc.Miss[2][3] != 81 {
		t.Fatalf("gt first = %d conflict = %d, want 9 and 81", vpc.Miss[2][0], vpc.Miss[2][3])
	}
	if vpc.OverflowShare != 1 {
		t.Fatalf("overflow share = %v, want 1", vpc.OverflowShare)
	}
	for _, v := range []string{"no-under", "ideal"} {
		r := run(tr, 4096, 8, 18, v, fa, 0, len(dsts))
		if sumMiss(r) != 9 || r.OverflowShare != 0 {
			t.Fatalf("%s: misses = %d overflow = %v, want 9 and 0", v, sumMiss(r), r.OverflowShare)
		}
	}
	if r := run(tr, 4096, 8, 18, "no-over", fa, 0, 0); sumMiss(r) != 90 {
		t.Fatalf("no-over misses = %d, want 90", sumMiss(r))
	}
	// FA は 9 個とも入る
	if r := faResult(tr, 4096, 18, fa); sumMiss(r) != 9 {
		t.Fatalf("fa misses = %d, want 9", sumMiss(r))
	}
}

// randomTrace は、上位 8 bit ごとに leaf 長を決めた trace（leaf どうしが入れ子にならない）。
func randomTrace(n int, seed int64) *trace {
	rng := rand.New(rand.NewSource(seed))
	lenOf := map[uint32]int{}
	t := &trace{}
	for i := 0; i < n; i++ {
		top := uint32(rng.Intn(6))
		dst := top<<24 | uint32(rng.Intn(1<<16))<<8 | uint32(rng.Intn(256))
		if rng.Intn(4) == 0 { // 近いアドレスに偏らせる
			dst = top<<24 | uint32(rng.Intn(64))<<8
		}
		l, ok := lenOf[top]
		if !ok {
			l = []int{5, 12, 16, 18, 22, 24, 30}[rng.Intn(7)]
			lenOf[top] = l
		}
		t.append(dst, l)
	}
	return t
}

// refSetAssoc は素直に書いた set associative LRU（set ごとの slice、先頭が MRU）。
func refSetAssoc(t *trace, capacity, way int, idx func(dst uint32, clen int8) int) (hits uint64) {
	sets := make([][]uint64, capacity/way)
	for i, dst := range t.dst {
		s := idx(dst, t.clen[i])
		found := -1
		for j, k := range sets[s] {
			l := int(k & 0xff)
			if uint64(dst>>(32-l)) == k>>8 {
				found = j
			}
		}
		if found >= 0 {
			k := sets[s][found]
			sets[s] = append([]uint64{k}, append(append([]uint64{}, sets[s][:found]...), sets[s][found+1:]...)...)
			hits++
			continue
		}
		if t.clen[i] > 0 {
			sets[s] = append([]uint64{makeKey(dst, int(t.clen[i]))}, sets[s]...)
			if len(sets[s]) > way {
				sets[s] = sets[s][:way]
			}
		}
	}
	return hits
}

func TestMatchesReference(t *testing.T) {
	tr := randomTrace(200_000, 1)
	for _, c := range []int{256, 1024, 4096} {
		nsets := c / 8
		for _, l := range []int{9, 14, 18, 24} {
			want := refSetAssoc(tr, c, 8, func(d uint32, _ int8) int { return indexOf(d, l, nsets) })
			if got := staticHits(tr, len(tr.dst), c, 8, l); got != want {
				t.Fatalf("static c=%d L=%d: %d, want %d", c, l, got, want)
			}
			fa := faHits(tr, c)
			for _, v := range variants {
				want := refSetAssoc(tr, c, 8, func(d uint32, cl int8) int { return indexOf(d, indexLen(v, l, cl), nsets) })
				r := run(tr, c, 8, l, v, fa, 10_000, 10_000)
				if r.Hits != want {
					t.Fatalf("%s c=%d L=%d: hits %d, want %d", v, c, l, r.Hits, want)
				}
				if sumMiss(r) != r.Packets-r.Hits {
					t.Fatalf("%s: breakdown sums to %d, want %d", v, sumMiss(r), r.Packets-r.Hits)
				}
				// 初回参照と入れない packet の数は構成によらない
				fr := faResult(tr, c, l, fa)
				var f1, f2, u1, u2 uint64
				for g := range groups {
					f1 += r.Miss[g][0]
					f2 += fr.Miss[g][0]
					u1 += r.Miss[g][1]
					u2 += fr.Miss[g][1]
				}
				if f1 != f2 || u1 != u2 {
					t.Fatalf("%s: first %d/%d uncached %d/%d", v, f1, f2, u1, u2)
				}
				if v != "vpc" && v != "no-under" && r.DupShare != 0 {
					t.Fatalf("%s: dup share %v, want 0", v, r.DupShare)
				}
			}
		}
	}
}

func TestFAMatchesReference(t *testing.T) {
	tr := randomTrace(100_000, 2)
	for _, c := range []int{1, 7, 512} {
		var lru []uint64
		got := faHits(tr, c)
		for i, dst := range tr.dst {
			want := false
			if tr.clen[i] > 0 {
				k := makeKey(dst, int(tr.clen[i]))
				for j, x := range lru {
					if x == k {
						want = true
						lru = append(lru[:j], lru[j+1:]...)
						break
					}
				}
				lru = append([]uint64{k}, lru...)
				if len(lru) > c {
					lru = lru[:c]
				}
			}
			if got[i] != want {
				t.Fatalf("c=%d packet %d: %v, want %v", c, i, got[i], want)
			}
		}
	}
}

func TestChooseL(t *testing.T) {
	tr := randomTrace(50_000, 3)
	l, hits := chooseL(tr, 20_000, 1024, 8)
	for ll := minTagLen; ll <= maxTagLen; ll++ {
		if h := staticHits(tr, 20_000, 1024, 8, ll); h != hits[ll] {
			t.Fatalf("L=%d: %d, want %d", ll, hits[ll], h)
		}
		if hits[ll] > hits[l] || (hits[ll] == hits[l] && ll < l) {
			t.Fatalf("chose %d (%d hits) but L=%d has %d", l, hits[l], ll, hits[ll])
		}
	}
}

func TestReadDstLeaf(t *testing.T) {
	var b bytes.Buffer
	for _, p := range []struct {
		dst  uint32
		leaf int8
	}{{ip(1, 2, 3, 4), 5}, {ip(5, 6, 7, 8), 30}, {ip(9, 9, 9, 9), -1}, {ip(8, 8, 8, 8), 24}} {
		var x [5]byte
		binary.LittleEndian.PutUint32(x[:4], p.dst)
		x[4] = byte(p.leaf)
		b.Write(x[:])
	}
	tr := readDstLeaf(&b, 3)
	if len(tr.dst) != 3 || tr.dst[0] != ip(1, 2, 3, 4) {
		t.Fatalf("dst = %v", tr.dst)
	}
	if tr.clen[0] != 9 || tr.clen[1] != -1 || tr.clen[2] != -1 {
		t.Fatalf("clen = %v, want [9 -1 -1]", tr.clen)
	}
}
