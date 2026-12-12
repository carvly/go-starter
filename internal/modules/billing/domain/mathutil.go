package domain

import (
	"math/bits"
	"strings"

	"uuid"
)

// multiply 是金额乘以件数，两个乘数都不能为负；结果超过 2^62（留出余量，加总时也不会溢出）时返回 false。
func multiply(a, b int64) (int64, bool) {
	if a < 0 || b < 0 {
		return 0, false
	}
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	if hi != 0 || lo > 1<<62 {
		return 0, false
	}
	return int64(lo), true
}

// mulDivFloor 是 a × b ÷ c 向下取整，要求 0 ≤ a、0 ≤ b ≤ c、c > 0：结果不超过 a，中间的乘积用 128 位算，不会溢出。
func mulDivFloor(a, b, c int64) int64 {
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	q, _ := bits.Div64(hi, lo, uint64(c))
	return int64(q)
}

func normalizeUUID(s string) (string, bool) {
	u, err := uuid.Parse(strings.TrimSpace(s))
	if err != nil {
		return "", false
	}
	return u.String(), true
}
