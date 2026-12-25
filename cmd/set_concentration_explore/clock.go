package main

import (
	"bufio"
	"fmt"
	"os"
	"sync"
)

// clock は、bank 共有方式で entry に持たせる時刻の細かさ（何回の挿入で 1 進むか）と bit 数を変えて、
// ミス率と、正確な LRU と違う entry を追い出したときの損得を測る（#169）。
type clockSpec struct {
	name   string
	ls     []int
	period int // 何回の挿入（ミス）で時計を 1 進めるか。0 は packet ごとの正確な時刻（LRU）
	bits   int
}

const clockAges = 8

// clockBin は古さ（挿入回数）を、unit の 1・2・4・8・16・32・64 倍で区切る。
func clockBin(age, unit uint32) int {
	b := 0
	for b < clockAges-1 && age >= unit<<b {
		b++
	}
	return b
}

type clockStats struct {
	misses  uint64
	full    uint64            // 空きがなく追い出した回数
	tied    uint64            // full のうち、最も古い時刻の候補が 2 個以上あった回数
	tieSum  uint64            // 最も古い時刻の候補の数の合計
	differ  uint64            // full のうち、正確な LRU と違う entry を追い出した回数
	gapSum  uint64            // differ のときの、本当の最古との古さの差（挿入回数）の合計
	gapOver uint64            // differ のうち、その差が period 以上（時計の一周が原因）
	wrapped uint64            // full のうち、時計で表せる範囲より古い候補があった回数
	better  uint64            // differ のうち、追い出した方が、本当の最古より後に（または二度と）使われない
	worse   uint64            // differ のうち、追い出した方が先に使われる
	never   uint64            // differ のうち、どちらも二度と使われない
	hitAge  [clockAges]uint64 // hit した entry の、前に使ってからの挿入回数（容量/16 単位）
	oldAge  [clockAges]uint64 // 追い出すときの、本当の最古の古さ（同上）
}

// nextUses は、packet ごとに同じ経路が次に来る packet の番号を返す（来なければ MaxUint32）。
func (t *trace) nextUses() []uint32 {
	next := make([]uint32, len(t.dst))
	seen := map[uint64]uint32{}
	for i := len(t.dst) - 1; i >= 0; i-- {
		next[i] = ^uint32(0)
		p := int(t.clen[i])
		if p <= 0 {
			continue
		}
		key := uint64(t.dst[i]&maskOf(p))<<8 | uint64(p)
		if n, ok := seen[key]; ok {
			next[i] = n
		}
		seen[key] = uint32(i)
	}
	return next
}

// runClock の置換は runBanks の any（period 0）・tBxF と同じ。同点のときの選び方も approx と同じ。
// next が nil なら、損得と古さは測らない。
func runClock(t *trace, next []uint32, capacity, way int, s clockSpec) clockStats {
	nb := len(s.ls)
	w := way / nb
	nsets := uint32(capacity / way)
	unit := uint32(capacity / 16)
	a := make([]line, capacity)
	stamp := make([]uint32, capacity)
	last := make([]uint32, capacity) // 最後に使ったときの挿入回数
	mask := uint32(1)<<s.bits - 1    // bits = 32 なら全 bit 1
	var tick, inserted uint32
	count, rot := 0, 0
	var st clockStats
	var base [16]int
	var cand [16]int
	for i, dst := range t.dst {
		now := uint32(i + 1)
		hit := false
		for b, l := range s.ls {
			base[b] = (b*int(nsets) + int(t.hash[l][i]&(nsets-1))) * w
			if k := find(a[base[b]:base[b]+w], dst); k >= 0 {
				k += base[b]
				if next != nil {
					st.hitAge[clockBin(inserted-last[k], unit)]++
				}
				a[k].ts, last[k], stamp[k] = now, inserted, tick
				hit = true
				break
			}
		}
		if hit {
			continue
		}
		st.misses++
		p := int(t.clen[i])
		if p <= 0 {
			continue
		}
		n, lru := 0, -1
		empty := -1
		for b := range nb {
			for k := base[b]; k < base[b]+w; k++ {
				cand[n] = k
				n++
				if a[k].mask == 0 && empty < 0 {
					empty = k
				}
				if lru < 0 || a[k].ts < a[lru].ts {
					lru = k
				}
			}
		}
		best := empty
		if empty < 0 {
			best = lru
			if s.period > 0 {
				bestAge, ties := -1, uint64(0)
				for j := range n {
					k := cand[(rot+j)%n]
					switch age := int((tick - stamp[k]) & mask); {
					case age > bestAge:
						best, bestAge, ties = k, age, 1
					case age == bestAge:
						ties++
					}
				}
				rot++
				st.tieSum += ties
				if ties > 1 {
					st.tied++
				}
			}
			st.full++
			if next != nil {
				st.oldAge[clockBin(inserted-last[lru], unit)]++
				if s.period > 0 && s.bits < 32 && inserted-last[lru] >= uint32(s.period)<<s.bits {
					st.wrapped++
				}
				if best != lru {
					st.differ++
					gap := last[best] - last[lru]
					st.gapSum += uint64(gap)
					if gap >= uint32(s.period) {
						st.gapOver++
					}
					switch x, y := next[a[best].ts-1], next[a[lru].ts-1]; {
					case x == y: // どちらも二度と来ない（同じ packet で使われることはない）
						st.never++
					case x > y:
						st.better++
					default:
						st.worse++
					}
				}
			}
		}
		m := maskOf(p)
		a[best] = line{dst & m, m, now}
		stamp[best] = tick
		last[best] = inserted // stamp と同じく、時計を進める前の値
		inserted++
		if s.period > 0 {
			if count++; count == s.period {
				count = 0
				tick = (tick + 1) & mask
			}
		}
	}
	return st
}

// writeClock は、構成を先頭 trainN packet のミスで選び、全 packet で測って縦長の CSV に書く。
// 名前に -own が付くものは L をその方式で選び直す（本来の選び方）。付かないものは正確な LRU で選んだ L にそろえ、時刻だけを比べる。
func writeClock(t *trace, name, path string, caps []int, way, trainN, par int) error {
	head := t.first(trainN)
	next := t.nextUses()
	cands := subsets([]int{8, 10, 12, 14, 16, 18, 20, 22, 24}, 4)
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	fmt.Fprintln(w, "trace,capacity,config,L,stat,key,value")
	each := func(n int, fn func(int)) {
		sem := make(chan struct{}, par)
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				fn(i)
				<-sem
			}()
		}
		wg.Wait()
	}
	type run struct {
		capacity int
		spec     clockSpec
	}
	var runs []run
	for _, c := range caps {
		pick := func(period, bits int) []int {
			miss := make([]uint64, len(cands))
			each(len(cands), func(i int) { miss[i] = runClock(head, nil, c, way, clockSpec{"", cands[i], period, bits}).misses })
			b := 0
			for i := range miss {
				if miss[i] < miss[b] {
					b = i
				}
			}
			return cands[b]
		}
		ls := pick(0, 32)
		for _, s := range []clockSpec{
			{"lru", ls, 0, 32},
			{"32bit-1miss", ls, 1, 32},
			{"32bit-coarse", ls, c / 16, 32},
			{"4bit-coarse", ls, c / 16, 4},
			{"4bit-1miss", ls, 1, 4},
			{"32bit-1miss-own", pick(1, 32), 1, 32},
			{"4bit-coarse-own", pick(c/16, 4), c / 16, 4},
		} {
			runs = append(runs, run{c, s})
		}
	}
	res := make([]clockStats, len(runs))
	each(len(runs), func(i int) { res[i] = runClock(t, next, runs[i].capacity, way, runs[i].spec) })
	for i, r := range runs {
		st := res[i]
		put := func(stat string, key int, v uint64) {
			fmt.Fprintf(w, "%s,%d,%s,L=%s,%s,%d,%d\n", name, r.capacity, r.spec.name, joinInts(r.spec.ls), stat, key, v)
		}
		put("packets", 0, uint64(len(t.dst)))
		for _, x := range []struct {
			n string
			v uint64
		}{{"misses", st.misses}, {"full", st.full}, {"tied", st.tied}, {"tie_sum", st.tieSum}, {"differ", st.differ},
			{"gap_sum", st.gapSum}, {"gap_over", st.gapOver}, {"wrapped", st.wrapped},
			{"better", st.better}, {"worse", st.worse}, {"never", st.never}} {
			put(x.n, 0, x.v)
		}
		for b := range clockAges {
			put("hit_age", b, st.hitAge[b])
			put("old_age", b, st.oldAge[b])
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Close()
}
