package main

// ミス 1 回ごとの突き合わせ（-match-joint、#171）。
//
// VPC・重複格納なし・set 集中なし・両方なし（Oracle）の 4 構成に同じ packet を流し、packet ごとに 4 構成の hit / miss の
// 組を数える。ミス数の差し引き（-match-breakdown の Shapley 値）では、消えたミスと新しく増えたミスが打ち消し合って見えないので、
// VPC のミス 1 回ずつが「どの原因を消すと hit に変わるか」を直接数えて確かめる。

import (
	"fmt"

	"test-module/cache"
)

const (
	jointVPC = 1 << iota
	jointNoDup
	jointNoConc
	jointBoth
)

// jointStates は packet の状態。uncached は挿入しない packet、first は entry の初回参照、
// fa_hit / fa_miss は 2 回目以降で同じ entry 数の fully associative LRU が hit / miss。
var jointStates = []string{"uncached", "first", "fa_hit", "fa_miss"}

type jointCounter struct {
	runs   [4]int // VPC・重複格納なし・set 集中なし・両方なしの順の run の番号
	l      int
	counts [4][4][16]uint64 // [group][state][hit の組]
}

type jointCountJSON struct {
	Group   string `json:"group"` // lt（p < L）・eq・gt・na
	State   string `json:"state"`
	VPC     bool   `json:"vpc"` // true なら hit
	NoDup   bool   `json:"no_dup"`
	NoConc  bool   `json:"no_conc"`
	Both    bool   `json:"both"`
	Packets uint64 `json:"packets"`
}

func newJointCounter(types []int) (*jointCounter, error) {
	if len(types) != 4 {
		return nil, fmt.Errorf("-match-joint には VPC・重複格納なし・set 集中なし・両方なしの 4 構成が要る（%d 個）", len(types))
	}
	l := matchIndexL(types[0])
	want := []int{
		cache.CACHE_INDEX_TYPE_PREFIX_CRC_BASE + l, cache.CACHE_INDEX_TYPE_NO_DUP_CRC_BASE + l,
		cache.CACHE_INDEX_TYPE_NO_CONC_CRC_BASE + l, cache.CACHE_INDEX_TYPE_IDEAL_ENTRY,
	}
	for i := range want {
		if l == 0 || types[i] != want[i] {
			return nil, fmt.Errorf("-match-joint の構成は 1500+L,1300+L,1400+L,50 の順にする: %v", types)
		}
	}
	return &jointCounter{runs: [4]int{0, 1, 2, 3}, l: l}, nil
}

func (j *jointCounter) after(runs []runState, cur *packetInfo) {
	mask := 0
	for i, r := range j.runs {
		if runs[r].lastHit {
			mask |= 1 << i
		}
	}
	group, state := 3, 0
	if cur.ok {
		switch {
		case int(cur.length) < j.l:
			group = 0
		case int(cur.length) == j.l:
			group = 1
		default:
			group = 2
		}
		switch {
		case !cur.wasSeen:
			state = 1
		case cur.faHit:
			state = 2
		default:
			state = 3
		}
	}
	j.counts[group][state][mask]++
}

func (j *jointCounter) json() []jointCountJSON {
	var out []jointCountJSON
	for g := range j.counts {
		for s := range j.counts[g] {
			for m, n := range j.counts[g][s] {
				if n > 0 {
					out = append(out, jointCountJSON{
						Group: matchGroups[g], State: jointStates[s], VPC: m&jointVPC != 0, NoDup: m&jointNoDup != 0,
						NoConc: m&jointNoConc != 0, Both: m&jointBoth != 0, Packets: n,
					})
				}
			}
		}
	}
	return out
}
