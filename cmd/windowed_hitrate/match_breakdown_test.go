package main

// #163（-match-breakdown）のテスト。

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"test-module/cache"
)

func writeFixture(t *testing.T, rules, dsts []string) (rule, trace string) {
	t.Helper()
	dir := t.TempDir()
	rule = filepath.Join(dir, "rule.txt")
	trace = filepath.Join(dir, "trace.txt")
	if err := os.WriteFile(rule, []byte(strings.Join(rules, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, d := range dsts {
		lines = append(lines, "0 0 1.1.1.1 "+d+" tcp 1 2")
	}
	if err := os.WriteFile(trace, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return rule, trace
}

func tagLength(way int) [][2]int {
	out := make([][2]int, way)
	for i := range out {
		out[i] = [2]int{9, 24}
	}
	return out
}

func matchByType(got breakdownJSON) map[int]matchObserverJSON {
	m := map[int]matchObserverJSON{}
	for _, o := range got.MatchObservers {
		m[o.CacheIndexType] = o
	}
	return m
}

func sumCategory(o matchObserverJSON, category string) uint64 {
	var s uint64
	for _, g := range matchGroups {
		s += o.Misses[g][category]
	}
	return s
}

// 乱数の trace で、どの構成でも分類の合計が cache のミス数と一致し、初回参照・挿入しない packet の数は構成によらないこと。
func TestMatchBreakdownConsistent(t *testing.T) {
	rule, trace := writeBreakdownFixture(t, 6000)
	types := []int{
		cache.CACHE_INDEX_TYPE_PREFIX_DIRECT_BASE + 18, cache.CACHE_INDEX_TYPE_PREFIX_CRC_BASE + 18,
		cache.CACHE_INDEX_TYPE_NO_DUP_DIRECT_BASE + 18, cache.CACHE_INDEX_TYPE_NO_CONC_DIRECT_BASE + 18,
		cache.CACHE_INDEX_TYPE_NO_DUP_CRC_BASE + 18, cache.CACHE_INDEX_TYPE_NO_CONC_CRC_BASE + 18,
		cache.CACHE_INDEX_TYPE_ENTRY_DIRECT, cache.CACHE_INDEX_TYPE_IDEAL_ENTRY,
	}
	opts := options{
		ruleFile: rule, trace: trace, way: 8, windows: []uint64{1000}, insertionPolicy: "exclusive",
		psCapacity: 64, psIndexTypes: types, cacheTagLength: tagLengthWay8,
		breakdownJSON: filepath.Join(t.TempDir(), "b.json"), breakdownWindow: 1000, matchBreakdown: true,
	}
	runs, got := runBreakdown(t, opts)
	if len(got.MatchObservers) != len(types) {
		t.Fatalf("match observers = %d", len(got.MatchObservers))
	}
	for i, o := range got.MatchObservers {
		r := runs[i]
		if o.Hits != r.cumulativeHits {
			t.Fatalf("%s: hits %d、cache は %d", o.ConfigID, o.Hits, r.cumulativeHits)
		}
		var misses uint64
		for _, c := range matchCategories {
			misses += sumCategory(o, c)
		}
		if misses != r.cumulativePackets-r.cumulativeHits {
			t.Fatalf("%s: 分類の合計 %d、ミスは %d", o.ConfigID, misses, r.cumulativePackets-r.cumulativeHits)
		}
		if sumCategory(o, "uncached") != got.Rejected || sumCategory(o, "first") != got.FirstReferences {
			t.Fatalf("%s: uncached %d first %d、全体は %d %d", o.ConfigID, sumCategory(o, "uncached"), sumCategory(o, "first"), got.Rejected, got.FirstReferences)
		}
		// 重複の初回ミスは p < L でだけ起きる。重複を消した構成では 0
		for _, g := range []string{"eq", "gt", "na"} {
			if o.Misses[g]["dup_first"] != 0 {
				t.Fatalf("%s: %s に dup_first %d", o.ConfigID, g, o.Misses[g]["dup_first"])
			}
		}
		kind, _, _, _ := cache.DecodeMatchIndexType(o.CacheIndexType)
		if (kind == "no-dup" || kind == "entry" || o.CacheIndexType == cache.CACHE_INDEX_TYPE_IDEAL_ENTRY) && sumCategory(o, "dup_first") != 0 {
			t.Fatalf("%s: 重複が無いのに dup_first %d", o.ConfigID, sumCategory(o, "dup_first"))
		}
		// 原因で分けた数の合計は conflict + capacity
		if o.L > 0 {
			for _, g := range matchGroups {
				var s uint64
				for _, c := range []string{"conflict", "capacity"} {
					for _, k := range matchCauses {
						s += o.CauseMisses[g][c][k]
					}
				}
				if s != o.Misses[g]["conflict"]+o.Misses[g]["capacity"] {
					t.Fatalf("%s %s: 原因の合計 %d、conflict+capacity %d", o.ConfigID, g, s, o.Misses[g]["conflict"]+o.Misses[g]["capacity"])
				}
			}
		}
	}
	// fixture には p < 18 の entry（/9・/12・/16）があるので、VPC（direct /18）には dup_first が出る
	byType := matchByType(got)
	if sumCategory(byType[cache.CACHE_INDEX_TYPE_PREFIX_DIRECT_BASE+18], "dup_first") == 0 {
		t.Fatalf("VPC direct /18 に dup_first が無い")
	}
}

// set 集中: 同じ /18 の中の /24 が 9 個あると、VPC（L=18）では 8-way の 1 set を取り合って毎回ミスし、
// その追い出しはすべて set 集中が原因になる。set 集中を消すと 9 個とも残る。
func TestMatchBreakdownConcentration(t *testing.T) {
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
	types := []int{
		cache.CACHE_INDEX_TYPE_PREFIX_DIRECT_BASE + 18, cache.CACHE_INDEX_TYPE_PREFIX_CRC_BASE + 18,
		cache.CACHE_INDEX_TYPE_NO_CONC_DIRECT_BASE + 18, cache.CACHE_INDEX_TYPE_ENTRY_DIRECT,
	}
	opts := options{
		ruleFile: rule, trace: trace, way: 8, windows: []uint64{90}, insertionPolicy: "exclusive",
		psCapacity: 64, psIndexTypes: types, cacheTagLength: tagLength(8),
		breakdownJSON: filepath.Join(t.TempDir(), "b.json"), breakdownWindow: 90, matchBreakdown: true,
	}
	_, got := runBreakdown(t, opts)
	byType := matchByType(got)
	for _, typ := range types[:2] {
		o := byType[typ]
		if o.Hits != 0 || o.Misses["gt"]["first"] != 9 || o.Misses["gt"]["conflict"] != 81 {
			t.Fatalf("%s: hits %d misses %v", o.ConfigID, o.Hits, o.Misses["gt"])
		}
		if o.CauseMisses["gt"]["conflict"]["conc"] != 81 || o.Evictions["conc"] != 82 {
			t.Fatalf("%s: cause %v evictions %v", o.ConfigID, o.CauseMisses["gt"]["conflict"], o.Evictions)
		}
	}
	for _, typ := range types[2:] {
		if o := byType[typ]; o.Hits != 81 {
			t.Fatalf("%s: hits %d、81 のはず", o.ConfigID, o.Hits)
		}
	}
}

// 重複格納: /16 の entry は L=18 では 2 つの set（2 set・2-way）に copy として入る。
// B, A0, A1, C, B の順で、C を入れるときの set 0 は [A の copy, B] で、A の copy が set 1 にもあるので
// B の追い出しの原因は重複格納。最後の B は conflict（FA なら hit）で、原因は dup。
func TestMatchBreakdownDuplicate(t *testing.T) {
	rules := []string{"0.0.0.0 0 0", "10.0.0.0 16 1", "192.168.0.0 24 2", "172.16.0.0 24 3"}
	dsts := []string{"192.168.0.1", "10.0.0.1", "10.0.64.1", "172.16.0.1", "192.168.0.1"}
	rule, trace := writeFixture(t, rules, dsts)
	opts := options{
		ruleFile: rule, trace: trace, way: 2, windows: []uint64{5}, insertionPolicy: "exclusive",
		psCapacity: 4, psIndexTypes: []int{cache.CACHE_INDEX_TYPE_PREFIX_DIRECT_BASE + 18}, cacheTagLength: tagLength(2),
		breakdownJSON: filepath.Join(t.TempDir(), "b.json"), breakdownWindow: 5, matchBreakdown: true,
	}
	_, got := runBreakdown(t, opts)
	o := got.MatchObservers[0]
	if o.Hits != 0 || o.Misses["lt"]["first"] != 1 || o.Misses["lt"]["dup_first"] != 1 ||
		o.Misses["eq"]["first"] != 0 || o.Misses["gt"]["first"] != 2 || o.Misses["gt"]["conflict"] != 1 {
		t.Fatalf("hits %d misses %v", o.Hits, o.Misses)
	}
	if o.CauseMisses["gt"]["conflict"]["dup"] != 1 {
		t.Fatalf("cause %v", o.CauseMisses["gt"]["conflict"])
	}
}
