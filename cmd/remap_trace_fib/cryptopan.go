package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
)

// cryptoPAn は Crypto-PAn（Xu ら、AES-128）の prefix-preserving 匿名化。
// 2 つの address が上位 k bit を共有していれば、変換後もちょうど上位 k bit を共有する。
type cryptoPAn struct {
	block cipher.Block
	pad   [16]byte
}

// newCryptoPAn の key は 32 byte（前半が AES の鍵、後半が pad の元）。
func newCryptoPAn(key [32]byte) (*cryptoPAn, error) {
	block, err := aes.NewCipher(key[:16])
	if err != nil {
		return nil, err
	}
	c := &cryptoPAn{block: block}
	block.Encrypt(c.pad[:], key[16:])
	return c, nil
}

// cryptoPAnKey は seed から再現できる 32 byte の鍵を作る（評価用。秘匿のための鍵ではない）。
func cryptoPAnKey(seed int64) [32]byte {
	return sha256.Sum256([]byte(fmt.Sprintf("remap_trace_fib cryptopan seed %d", seed)))
}

func (c *cryptoPAn) anonymize(addr uint32) uint32 {
	var in, out [16]byte
	in = c.pad
	padHead := binary.BigEndian.Uint32(c.pad[:4])
	var flip uint32
	for pos := 0; pos < 32; pos++ {
		// 上位 pos bit は元の address、残りは pad
		mask := prefixMask(pos)
		binary.BigEndian.PutUint32(in[:4], addr&mask|padHead&^mask)
		c.block.Encrypt(out[:], in[:])
		flip |= uint32(out[0]>>7) << (31 - pos)
	}
	return addr ^ flip
}
