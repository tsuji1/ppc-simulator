package main

import (
	"slices"
	"testing"
)

func TestKnockLs(t *testing.T) {
	ls := []int{12, 16, 18, 22}
	if got := noLong(ls, 16); !slices.Equal(got, []int{12, 16, 16, 16}) {
		t.Errorf("長い bank を外す: %v", got)
	}
	if got := noShort(ls, 16); !slices.Equal(got, []int{16, 16, 18, 22}) {
		t.Errorf("短い bank を外す: %v", got)
	}
	if !slices.Equal(ls, []int{12, 16, 18, 22}) {
		t.Errorf("元の L_i を書き換えている: %v", ls)
	}
}

// hash が同じなら、L_i が同じ 4 bank は 16-way の VPC と packet ごとに同じ結果になる。hash を変えると同じにならない。
func TestSameHashSameLiIsOneBank(t *testing.T) {
	tr := randomTrace(40000)
	const c = 1024
	one := bankHits(tr, c, 16, []int{16}, false)
	four := []int{16, 16, 16, 16}
	if !slices.Equal(one, bankHits(tr, c, 16, four, false)) {
		t.Error("hash が同じなら、今の VPC と同じはず")
	}
	if slices.Equal(one, bankHits(tr, c, 16, four, true)) {
		t.Error("hash を bank ごとに変えたら、違う結果になるはず")
	}
}

// 同一入力衝突は長い L_i の bank が、重複格納は短い L_i の bank が消す。
func TestKnockRestoresExpectedCause(t *testing.T) {
	const c = 1024
	ls := []int{12, 16, 18, 22}
	// 同じ /16 の下の、上位 22 bit が違う /24 が 40 本
	var p [][2]uint32
	for i := uint32(0); i < 4000; i++ {
		p = append(p, [2]uint32{10<<24 | (i%40)<<10, 24})
	}
	tr := mk(p...)
	if h := countTrue(bankHits(tr, c, 16, noLong(ls, 16), true)); h != 0 {
		t.Errorf("長い bank が無ければ 1 つも hit しないはず: %d", h)
	}
	if h := countTrue(bankHits(tr, c, 16, noShort(ls, 16), true)); h < 3500 {
		t.Errorf("長い bank があれば、ほぼ hit するはず: %d", h)
	}
	// 1 本の /12 に、いろいろな宛先が 1 回ずつ来る（今の VPC の L_i = 16 では、宛先の /16 ごとに別の set）
	p = nil
	for i := uint32(0); i < 16; i++ {
		p = append(p, [2]uint32{20<<24 | i<<16, 12})
	}
	tr = mk(p...)
	short := countTrue(bankHits(tr, c, 16, noLong(ls, 16), true))
	long := countTrue(bankHits(tr, c, 16, noShort(ls, 16), true))
	if short != 15 {
		t.Errorf("短い bank があれば、2 個目の宛先から hit するはず: %d", short)
	}
	if long >= short {
		t.Errorf("短い bank が無ければ、もっとミスするはず: %d", long)
	}
}
