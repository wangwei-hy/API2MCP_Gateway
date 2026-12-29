// 小工具：随机字节与大整数构造，避免在 verify.go 顶部引入更多导出名。

package jwtverify

import (
	"crypto/rand"
	"io"
	"math/big"
)

func cryptoRandRead(buf []byte) (int, error) {
	return io.ReadFull(rand.Reader, buf)
}

func newBigInt(b []byte) *big.Int {
	return new(big.Int).SetBytes(b)
}
