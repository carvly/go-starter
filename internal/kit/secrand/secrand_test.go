package secrand_test

import (
	"encoding/hex"
	"testing"

	"app.local/internal/kit/secrand"
)

func TestRandomAndHash(t *testing.T) {
	if got := len(secrand.Hex(24)); got != 48 {
		t.Fatalf("Hex length = %d, want 48", got)
	}
	if _, err := hex.DecodeString(secrand.Hex(24)); err != nil {
		t.Fatal(err)
	}
	first, second := secrand.URL(32), secrand.URL(32)
	if first == second {
		t.Fatal("两次随机值相同")
	}
	if got := secrand.Hash("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("Hash = %q", got)
	}
}

func TestDigits(t *testing.T) {
	seen := map[byte]bool{}
	for range 200 {
		v := secrand.Digits(6)
		if len(v) != 6 {
			t.Fatalf("Digits(6) = %q", v)
		}
		for i := range len(v) {
			if v[i] < '0' || v[i] > '9' {
				t.Fatalf("Digits(6) = %q，含非数字", v)
			}
			seen[v[i]] = true
		}
	}
	if len(seen) != 10 {
		t.Errorf("1200 位里只出现了 %d 种数字", len(seen))
	}
}
