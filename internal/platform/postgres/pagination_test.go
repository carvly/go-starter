package postgres_test

import (
	"encoding/base64"
	"testing"
	"time"

	"app.local/internal/platform/postgres"
)

func TestCursor_RoundTrip(t *testing.T) {
	at := time.Unix(0, 1_700_000_000_123_456_789)
	const want = "0199f1a2-3b4c-7d5e-8f60-718293a4b5c6"
	createdAt, id, ok, err := postgres.DecodeCursor(postgres.EncodeCursor(at, want))
	if err != nil || !ok || !createdAt.Equal(at) || id != want {
		t.Errorf("DecodeCursor = %v, %q, %v, %v", createdAt, id, ok, err)
	}
}

func TestDecodeCursor_EmptyMeansFirstPage(t *testing.T) {
	if _, _, ok, err := postgres.DecodeCursor(""); ok || err != nil {
		t.Errorf("DecodeCursor(\"\") ok = %v, err = %v, want false, nil", ok, err)
	}
}

func TestDecodeCursor_Invalid(t *testing.T) {
	notUUID := base64.RawURLEncoding.EncodeToString([]byte("1700000000|not-a-uuid"))
	for _, c := range []string{"not-a-valid-cursor!!", "bm9waXBl", notUUID} {
		if _, _, _, err := postgres.DecodeCursor(c); err == nil {
			t.Errorf("DecodeCursor(%q) 应该返回错误", c)
		}
	}
}

func TestCursorLimit_FallsBackOutsideRange(t *testing.T) {
	for limit, want := range map[int]int{0: 20, -1: 20, 101: 20, 1: 1, 100: 100} {
		if got := postgres.CursorLimit(limit, 20, 100); got != want {
			t.Errorf("CursorLimit(%d) = %d, want %d", limit, got, want)
		}
	}
}

func TestCursorPage_CutsExtraRowIntoCursor(t *testing.T) {
	type row struct {
		at time.Time
		id string
	}
	base := time.Unix(1_700_000_000, 0)
	rows := []row{{base.Add(2), "0199f1a2-3b4c-7d5e-8f60-000000000003"}, {base.Add(1), "0199f1a2-3b4c-7d5e-8f60-000000000002"}, {base, "0199f1a2-3b4c-7d5e-8f60-000000000001"}}
	key := func(r row) (time.Time, string) { return r.at, r.id }

	page, next := postgres.CursorPage(rows, 2, key)
	if len(page) != 2 || next != postgres.EncodeCursor(rows[1].at, rows[1].id) {
		t.Errorf("多一行时 = %d 条, next=%q", len(page), next)
	}
	if page, next := postgres.CursorPage(rows[:2], 2, key); len(page) != 2 || next != "" {
		t.Errorf("没有多一行时 = %d 条, next=%q, want 2 条、没有下一页", len(page), next)
	}
	if page, next := postgres.CursorPage(rows, 0, key); len(page) != 3 || next != "" {
		t.Errorf("limit=0 = %d 条, next=%q, want 原样返回、不越界", len(page), next)
	}
}
