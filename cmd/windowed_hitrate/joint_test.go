package main

// -match-joint と -set-hash（#171）のテスト。

import (
	"path/filepath"
	"strconv"
	"testing"

	"test-module/cache"
)

func jointTypes(l int) []int {
	return []int{
		cache.CACHE_INDEX_TYPE_PREFIX_CRC_BASE + l, cache.CACHE_INDEX_TYPE_NO_DUP_CRC_BASE + l,
		cache.CACHE_INDEX_TYPE_NO_CONC_CRC_BASE + l, cache.CACHE_INDEX_TYPE_IDEAL_ENTRY,
	}
}

func jointSum(js []jointCountJSON, ok func(jointCountJSON) bool) uint64 {
	var n uint64
	for _, j := range js {
		if ok(j) {
			n += j.Packets
		}
	}
	return n
}

// どのハッシュでも、組の数を足すと packet 数・各構成の hit 数に一致し、初回参照・挿入しない packet はどの構成でもミスする。
func TestJointMatchesHits(t *testing.T) {
	t.Cleanup(func() { cache.UseSetHash(cache.SetHashIEEE) })
	rule, trace := writeBreakdownFixture(t, 6000)
	seen := map[uint64]bool{}
	for _, h := range []string{cache.SetHashIEEE, cache.SetHashCastagnoli, cache.SetHashMix1, cache.SetHashMix2} {
		if err := cache.UseSetHash(h); err != nil {
			t.Fatal(err)
		}
		opts := options{
			ruleFile: rule, trace: trace, way: 8, windows: []uint64{1000}, insertionPolicy: "exclusive",
			psCapacity: 64, psIndexTypes: jointTypes(18), cacheTagLength: tagLengthWay8,
			breakdownJSON: filepath.Join(t.TempDir(), "b.json"), breakdownWindow: 1000, matchJoint: true, setHash: h,
		}
		runs, got := runBreakdown(t, opts)
		if got.SetHash != h {
			t.Fatalf("set_hash = %q", got.SetHash)
		}
		if n := jointSum(got.Joint, func(jointCountJSON) bool { return true }); n != got.Packets {
			t.Fatalf("%s: 合計 %d、packet は %d", h, n, got.Packets)
		}
		hit := []func(jointCountJSON) bool{
			func(j jointCountJSON) bool { return j.VPC }, func(j jointCountJSON) bool { return j.NoDup },
			func(j jointCountJSON) bool { return j.NoConc }, func(j jointCountJSON) bool { return j.Both },
		}
		for i, f := range hit {
			if n := jointSum(got.Joint, f); n != runs[i].cumulativeHits {
				t.Fatalf("%s 構成 %d: hit %d、cache は %d", h, i, n, runs[i].cumulativeHits)
			}
		}
		for state, want := range map[string]uint64{"first": got.FirstReferences, "uncached": got.Rejected} {
			n := jointSum(got.Joint, func(j jointCountJSON) bool { return j.State == state })
			m := jointSum(got.Joint, func(j jointCountJSON) bool {
				return j.State == state && !j.VPC && !j.NoDup && !j.NoConc && !j.Both
			})
			if n != want || m != want {
				t.Fatalf("%s %s: %d（全構成でミス %d）、%d のはず", h, state, n, m, want)
			}
		}
		seen[runs[0].cumulativeHits] = true
	}
	if len(seen) < 2 {
		t.Fatal("ハッシュを変えても VPC の hit 数が変わらない（切り替えが効いていない）")
	}
}

// 正解の分かる trace 1: 同じ /18 の中の /24 が 9 個（8-way・1 set を取り合う）。消えるミスはすべて set 集中の分になる。
func TestJointPureConcentration(t *testing.T) {
	rules := []string{"0.0.0.0 0 0"}
	var dsts []string
	for c := 0; c < 9; c++ {
		rules = append(rules, "172.16."+strconv.Itoa(c)+".0 24 "+strconv.Itoa(c+1))
	}
	for r := 0; r < 10; r++ {
		for c := 0; c < 9; c++ {
			dsts = append(dsts, "172.16."+strconv.Itoa(c)+".1")
		}
	}
	rule, trace := writeFixture(t, rules, dsts)
	_, got := runBreakdown(t, options{
		ruleFile: rule, trace: trace, way: 8, windows: []uint64{90}, insertionPolicy: "exclusive",
		psCapacity: 64, psIndexTypes: jointTypes(18), cacheTagLength: tagLength(8),
		breakdownJSON: filepath.Join(t.TempDir(), "b.json"), breakdownWindow: 90, matchJoint: true, setHash: cache.SetHashIEEE,
	})
	conc := jointSum(got.Joint, func(j jointCountJSON) bool { return !j.VPC && !j.NoDup && j.NoConc && j.Both })
	rest := jointSum(got.Joint, func(j jointCountJSON) bool { return !j.VPC && !j.Both })
	if conc != 81 || rest != 9 {
		t.Fatalf("set 集中 %d（81 のはず）、残り %d（9 のはず）: %+v", conc, rest, got.Joint)
	}
}

// 正解の分かる trace 2: /16 の 1 entry を 4 つの /18 から 10 周参照する。余分な 3 回のミスはすべて重複格納の分になる。
func TestJointPureDuplicate(t *testing.T) {
	rules := []string{"0.0.0.0 0 0", "10.0.0.0 16 1"}
	var dsts []string
	for r := 0; r < 10; r++ {
		for c := 0; c < 4; c++ {
			dsts = append(dsts, "10.0."+strconv.Itoa(64*c)+".1")
		}
	}
	rule, trace := writeFixture(t, rules, dsts)
	_, got := runBreakdown(t, options{
		ruleFile: rule, trace: trace, way: 8, windows: []uint64{40}, insertionPolicy: "exclusive",
		psCapacity: 512, psIndexTypes: jointTypes(18), cacheTagLength: tagLength(8),
		breakdownJSON: filepath.Join(t.TempDir(), "b.json"), breakdownWindow: 40, matchJoint: true, setHash: cache.SetHashIEEE,
	})
	vpc := jointSum(got.Joint, func(j jointCountJSON) bool { return !j.VPC })
	dup := jointSum(got.Joint, func(j jointCountJSON) bool { return !j.VPC && j.NoDup && !j.NoConc && j.Both })
	rest := jointSum(got.Joint, func(j jointCountJSON) bool { return !j.VPC && !j.Both })
	if rest != 1 || dup == 0 || vpc != dup+rest {
		t.Fatalf("VPC のミス %d、重複格納 %d、残り %d: %+v", vpc, dup, rest, got.Joint)
	}
}

func TestJointRejectsWrongTypes(t *testing.T) {
	types := jointTypes(18)
	types[1], types[2] = types[2], types[1]
	if _, err := newJointCounter(types); err == nil {
		t.Fatal("順番の違う構成を受け付けた")
	}
	if _, err := newJointCounter(types[:2]); err == nil {
		t.Fatal("足りない構成を受け付けた")
	}
	if err := cache.UseSetHash("nope"); err == nil {
		t.Fatal("知らないハッシュを受け付けた")
	}
}
