package cache

import (
	"fmt"
	"hash/crc32"
)

// set を選ぶハッシュの切り替え（#171）。ミスの原因の割合が、たまたま使った CRC32 の衝突の仕方に
// よらないかを確かめるための解析用で、評価の本番は既定の ieee（CRC32）を使う。
const (
	SetHashIEEE       = "ieee"       // CRC32（IEEE）。既定
	SetHashCastagnoli = "castagnoli" // CRC32C
	SetHashMix1       = "mix1"       // murmur3 の 32 bit の仕上げの関数（種 1）
	SetHashMix2       = "mix2"       // 同じ（種 2）
)

var setHash func(value uint32) uint32 // nil なら ieee

// UseSetHash は set を選ぶハッシュを切り替える。プロセス全体に効くので、cache を作る前に 1 回だけ呼ぶ。
func UseSetHash(name string) error {
	switch name {
	case SetHashIEEE:
		setHash = nil
	case SetHashCastagnoli:
		setHash = func(v uint32) uint32 { return crc32.Checksum(uint32ToBytes(v), skewCRC32Table) }
	case SetHashMix1:
		setHash = func(v uint32) uint32 { return mix32(v ^ 0x9e3779b9) }
	case SetHashMix2:
		setHash = func(v uint32) uint32 { return mix32(v ^ 0x5bd1e995) }
	default:
		return fmt.Errorf("知らない set のハッシュ: %q", name)
	}
	return nil
}

func mix32(h uint32) uint32 {
	h ^= h >> 16
	h *= 0x85ebca6b
	h ^= h >> 13
	h *= 0xc2b2ae35
	h ^= h >> 16
	return h
}
