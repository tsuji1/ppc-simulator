package cache

// #163 の index（重複格納なし・set 集中なし・entry direct・prefix CRC）のテスト。

import (
	"hash/crc32"
	"testing"

	"test-module/routingtable"
)

func newMatchTestCache(indexType int) *UnifiedCache {
	tags := make([][2]int, 16)
	for i := range tags {
		tags[i] = [2]int{1, 24}
	}
	return NewUnifiedCache(1024, 16, &routingtable.RoutingTablePatriciaTrie{}, indexType, tags, UnifiedCacheInsertionPolicyExclusive, false)
}

func crcSet(v uint32, sets uint32) uint {
	return uint(crc32.ChecksumIEEE([]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}) % sets)
}

func TestMatchIndexTypesSelectLength(t *testing.T) {
	const sets = 64 // 1024 entry / 16-way
	dst := uint32(0xC0A8_7B2D)
	cases := []struct {
		leaf int8
		p    int // 挿入する entry の長さ（tag 1-24）
	}{{0, 1}, {5, 5}, {12, 12}, {18, 18}, {22, 22}, {24, 24}, {30, 24}}
	const l = 18
	for _, c := range cases {
		f := &FiveTuple{Proto: IP_TCP, DstIP: dst, IsLeafIndex: c.leaf}
		want := map[int]int{
			CACHE_INDEX_TYPE_NO_DUP_DIRECT_BASE + l:  min(c.p, l),
			CACHE_INDEX_TYPE_NO_CONC_DIRECT_BASE + l: max(c.p, l),
			CACHE_INDEX_TYPE_NO_DUP_CRC_BASE + l:     min(c.p, l),
			CACHE_INDEX_TYPE_NO_CONC_CRC_BASE + l:    max(c.p, l),
			CACHE_INDEX_TYPE_PREFIX_CRC_BASE + l:     l,
			CACHE_INDEX_TYPE_ENTRY_DIRECT:            c.p,
		}
		for typ, n := range want {
			_, _, crc, ok := DecodeMatchIndexType(typ)
			if !ok {
				t.Fatalf("type %d を解釈できない", typ)
			}
			v := dst >> (32 - n)
			exp := uint(v) & (sets - 1)
			if crc {
				exp = crcSet(v, sets)
			}
			if got := newMatchTestCache(typ).setIdx(f); got != exp {
				t.Fatalf("leaf %d type %d: set %d、期待 %d（n=%d）", c.leaf, typ, got, exp, n)
			}
		}
	}
}

// prefix CRC（1500+L）は deprecated の CacheIndexType=L と同じ set を選ぶ。L 以上の no-dup CRC は Oracle（50）と同じ。
func TestMatchIndexTypesMatchExisting(t *testing.T) {
	for leaf := int8(-1); leaf <= 32; leaf++ {
		for _, dst := range []uint32{0x0A000001, 0xC0A87B2D, 0xAC10FFFF, 0x01020304} {
			f := &FiveTuple{Proto: IP_TCP, DstIP: dst, IsLeafIndex: leaf}
			for l := 6; l <= 24; l++ {
				if a, b := newMatchTestCache(CACHE_INDEX_TYPE_PREFIX_CRC_BASE+l).setIdx(f), newMatchTestCache(l).setIdx(f); a != b {
					t.Fatalf("L=%d: prefix CRC %d、CacheIndexType=L %d", l, a, b)
				}
			}
			if a, b := newMatchTestCache(CACHE_INDEX_TYPE_NO_DUP_CRC_BASE+24).setIdx(f), newMatchTestCache(CACHE_INDEX_TYPE_IDEAL_ENTRY).setIdx(f); a != b {
				t.Fatalf("leaf %d: no-dup CRC /24 %d、Oracle %d", leaf, a, b)
			}
		}
	}
	if _, _, _, ok := DecodeMatchIndexType(CACHE_INDEX_TYPE_PREFIX_DIRECT_BASE + 18); ok {
		t.Fatal("direct（118）を #163 の type と解釈した")
	}
}
