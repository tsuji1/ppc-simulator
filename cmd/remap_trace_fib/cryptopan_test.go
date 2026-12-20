package main

import (
	"encoding/binary"
	"math/bits"
	"math/rand"
	"net"
	"testing"
)

func ip4(s string) uint32 { return binary.BigEndian.Uint32(net.ParseIP(s).To4()) }

// Crypto-PAn の配布物に付いている sample の鍵と変換例。
func TestCryptoPAnSample(t *testing.T) {
	c, err := newCryptoPAn([32]byte{
		21, 34, 23, 141, 51, 164, 207, 128, 19, 10, 91, 22, 73, 144, 125, 16,
		216, 152, 143, 131, 121, 121, 101, 39, 98, 87, 76, 45, 42, 132, 34, 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"128.11.68.132":   "135.242.180.132",
		"129.118.74.4":    "134.136.186.123",
		"130.132.252.244": "133.68.164.234",
	} {
		if got := c.anonymize(ip4(in)); got != ip4(want) {
			t.Errorf("%s -> %s, want %s", in, appendIPv4(nil, got), want)
		}
	}
}

func TestCryptoPAnPreservesPrefix(t *testing.T) {
	c, err := newCryptoPAn(cryptoPAnKey(1))
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 2000; i++ {
		a := rng.Uint32()
		b := a ^ rng.Uint32()>>(i%32)
		if got, want := bits.LeadingZeros32(c.anonymize(a)^c.anonymize(b)), bits.LeadingZeros32(a^b); got != want {
			t.Fatalf("%08x %08x: 共有する bit 数 %d, want %d", a, b, got, want)
		}
	}
}

func TestCryptoPAnSeedChangesMapping(t *testing.T) {
	c1, _ := newCryptoPAn(cryptoPAnKey(1))
	c2, _ := newCryptoPAn(cryptoPAnKey(2))
	if a := ip4("192.0.2.1"); c1.anonymize(a) == c2.anonymize(a) {
		t.Fatal("seed を変えても同じ address になった")
	}
}
