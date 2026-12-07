package secrand

import (
	"crypto/rand"
	"fmt"
	"math/big"
)

var ten = big.NewInt(10)

// Digits 返回 n 位十进制数字串（可以有前导 0），每一位独立均匀取自 crypto/rand，用于短信验证码这类要人工输入的随机值。
func Digits(n int) string {
	b := make([]byte, n)
	for i := range b {
		d, err := rand.Int(rand.Reader, ten)
		if err != nil {
			panic(fmt.Sprintf("crypto/rand unavailable: %v", err))
		}
		b[i] = byte('0' + d.Int64())
	}
	return string(b)
}
