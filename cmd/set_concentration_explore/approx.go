package main

import (
	"fmt"
	"strings"
)

// approx は、全 bank の候補（way 個）から追い出す entry を、正確な時刻なしで選ぶ。
//
//	tBxF:    entry ごとに B bit の粗い時刻。時計は挿入（ミス）(容量×F/2^B) 回ごとに 1 進み、容量×F 回で一周する。
//	         一周した古い entry は新しく見える（回路と同じく補正しない）
//	hBxF:    bank の中は正確な LRU（4-way なら 2 bit の順位）で 1 個に絞り、bank の間だけ B bit の粗い時刻で比べる
//	nru:     entry ごとに 1 bit（最近使ったら 1）。0 の候補を選び、全部 1 なら候補の bit をすべて 0 にして選ぶ
//	nrulru:  bank の中は正確な LRU で 1 個に絞り、bank の間だけ 1 bit で比べる
//
// 同点のときは、見始める位置をミスごとにずらして先頭を選ぶ。
type approx struct {
	stamp   []uint8
	mask    uint8
	nru     bool
	perBank bool
	tick    uint8
	count   int
	period  int
	rot     int
	cand    []int
}

// newApprox は policy が近似の方式でなければ nil を返す。
func newApprox(policy string, capacity int) *approx {
	ap := &approx{stamp: make([]uint8, capacity)}
	switch policy {
	case "nrulru":
		ap.perBank = true
		fallthrough
	case "nru":
		ap.nru = true
		return ap
	}
	var bits, f int
	if n, err := fmt.Sscanf(strings.TrimLeft(policy, "th"), "%dx%d", &bits, &f); n != 2 || err != nil {
		return nil
	}
	ap.perBank = policy[0] == 'h'
	ap.mask = uint8(1<<bits - 1)
	ap.period = max(capacity*f>>bits, 1)
	return ap
}

func (ap *approx) touch(k int) {
	if ap.nru {
		ap.stamp[k] = 1
	} else {
		ap.stamp[k] = ap.tick
	}
}

func (ap *approx) inserted(k int) {
	ap.touch(k)
	if ap.nru {
		return
	}
	if ap.count++; ap.count == ap.period {
		ap.count = 0
		ap.tick = (ap.tick + 1) & ap.mask
	}
}

// pick は base[b] から始まる w 個ずつの候補から、追い出す entry の位置を返す。invalid があればそれを選ぶ。
func (ap *approx) pick(a []line, base []int, w int) int {
	ap.cand = ap.cand[:0]
	for _, b := range base {
		if ap.perBank {
			ap.cand = append(ap.cand, b+oldest(a[b:b+w]))
			continue
		}
		for k := b; k < b+w; k++ {
			ap.cand = append(ap.cand, k)
		}
	}
	for _, k := range ap.cand {
		if a[k].mask == 0 {
			return k
		}
	}
	n := len(ap.cand)
	best, bestAge := -1, -1
	for i := range n {
		k := ap.cand[(ap.rot+i)%n]
		age := int((ap.tick - ap.stamp[k]) & ap.mask)
		if ap.nru {
			age = 1 - int(ap.stamp[k])
		}
		if age > bestAge {
			best, bestAge = k, age
		}
	}
	ap.rot++
	if ap.nru && bestAge == 0 {
		for _, b := range base {
			clear(ap.stamp[b : b+w])
		}
	}
	return best
}
