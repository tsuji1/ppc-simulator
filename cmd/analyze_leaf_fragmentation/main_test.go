package main

import (
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"test-module/ipaddress"
	"test-module/routingtable"
)

func ip(a, b, c, d uint32) uint32 { return a<<24 | b<<16 | c<<8 | d }

func loadTestRules(t *testing.T, lines string) (*matcher, *tree, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.rule")
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	m, _, err := loadRules(path)
	if err != nil {
		t.Fatal(err)
	}
	return m, buildTree(m.rules), path
}

// /16 の中の /24 の数と位置で、/16 が分かれる leaf ブロック数が変わることを確かめる。
func TestStaticPiecesOfSlash16(t *testing.T) {
	cases := []struct {
		name  string
		rules string
		want  uint64
	}{
		{"/24 が 1 本", "0.0.0.0 0 x\n10.0.0.0 16 x\n10.0.5.0 24 x\n", 8},
		{"/24 が隣り合って 2 本", "0.0.0.0 0 x\n10.0.0.0 16 x\n10.0.0.0 24 x\n10.0.1.0 24 x\n", 7},
		{"/24 が離れて 2 本", "0.0.0.0 0 x\n10.0.0.0 16 x\n10.0.0.0 24 x\n10.0.128.0 24 x\n", 14},
		{"中に何も無い", "0.0.0.0 0 x\n10.0.0.0 16 x\n", 1},
	}
	for _, c := range cases {
		m, tr, _ := loadTestRules(t, c.rules)
		p := staticPieces(tr, m, 24)[prefixKey{network: ip(10, 0, 0, 0), length: 16}]
		if p == nil || p.cacheable != c.want || p.uncacheable != 0 {
			t.Errorf("%s: got %+v want cacheable=%d", c.name, p, c.want)
		}
	}
}

// /24 の中に /32 があると、/25〜/32 の leaf ブロックは格納範囲外（入らない）になる。
func TestStaticPiecesUncacheable(t *testing.T) {
	m, tr, _ := loadTestRules(t, "0.0.0.0 0 x\n10.0.5.0 24 x\n10.0.5.7 32 x\n")
	p := staticPieces(tr, m, 24)[prefixKey{network: ip(10, 0, 5, 0), length: 24}]
	if p == nil || p.cacheable != 0 || p.uncacheable != 8 {
		t.Fatalf("got %+v want cacheable=0 uncacheable=8", p)
	}
}

// leafLen がシミュレータの IsLeafIndex（main.go の IsLeaf の最小の i）と一致することを確かめる。
func TestLeafLenMatchesSimulator(t *testing.T) {
	rules := "0.0.0.0 0 x\n10.0.0.0 8 x\n10.0.0.0 16 x\n10.0.5.0 24 x\n10.0.128.0 24 x\n10.0.5.128 25 x\n10.0.5.7 32 x\n" +
		"10.1.0.0 20 x\n10.1.4.0 22 x\n192.168.0.0 16 x\n192.168.3.0 24 x\n"
	_, tr, path := loadTestRules(t, rules)
	fp, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	rt := routingtable.NewRoutingTablePatriciaTrie()
	rt.ReadRule(fp)
	fp.Close()
	rng := rand.New(rand.NewSource(1))
	bases := []uint32{ip(10, 0, 0, 0), ip(10, 1, 0, 0), ip(192, 168, 0, 0), ip(10, 0, 5, 0)}
	for n := 0; n < 3000; n++ {
		var dst uint32
		switch n % 3 {
		case 0:
			dst = rng.Uint32()
		case 1:
			dst = bases[rng.Intn(len(bases))] | rng.Uint32()&0xffff
		default:
			dst = bases[rng.Intn(len(bases))] | rng.Uint32()&0xff
		}
		want := -1
		for i := 0; i < 33; i++ {
			if rt.IsLeaf(ipaddress.NewIPaddress(dst), i) {
				want = i
				break
			}
		}
		if got := tr.leafLen(dst); got != want {
			t.Fatalf("dst %08x: leafLen=%d simulator=%d", dst, got, want)
		}
	}
}
