package domain

import (
	"testing"
	"time"
)

func TestParsePeriod(t *testing.T) {
	for in, want := range map[string]Period{
		"P1M":    {Months: 1},
		"P1Y":    {Years: 1},
		"P7D":    {Days: 7},
		"P2W":    {Days: 14},
		"P1Y6M":  {Years: 1, Months: 6},
		"P1M15D": {Months: 1, Days: 15},
	} {
		got, err := ParsePeriod(in)
		if err != nil || got != want {
			t.Errorf("ParsePeriod(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "P", "1M", "PM", "P0M", "P1H", "PT1H", "P1M1Y", "P1M1M", "P-1M", "P1", "P1001D"} {
		if _, err := ParsePeriod(in); err == nil {
			t.Errorf("ParsePeriod(%q) 应当报错", in)
		}
	}
}

func TestPeriod_AddToClampsToMonthEnd(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	anchor := time.Date(2026, 1, 31, 10, 30, 0, 0, loc)
	month := Period{Months: 1}
	want := []string{"2026-01-31", "2026-02-28", "2026-03-31", "2026-04-30", "2026-05-31"}
	for n, w := range want {
		if got := month.AddTo(anchor, n, loc).Format(time.DateOnly); got != w {
			t.Errorf("第 %d 个周期 = %s, want %s", n, got, w)
		}
	}
	// 闰年 2 月 29 日开通的年付，次年取 2 月 28 日。
	leap := time.Date(2028, 2, 29, 0, 0, 0, 0, loc)
	if got := (Period{Years: 1}).AddTo(leap, 1, loc).Format(time.DateOnly); got != "2029-02-28" {
		t.Errorf("闰日年付 = %s", got)
	}
	// 按 loc 的日历计算：UTC 的 1 月 31 日 20:00 在 +08:00 已是 2 月 1 日。
	utc := time.Date(2026, 1, 31, 20, 0, 0, 0, time.UTC)
	if got := month.AddTo(utc, 1, loc).In(loc).Format(time.DateOnly); got != "2026-03-01" {
		t.Errorf("跨时区 = %s, want 2026-03-01", got)
	}
	if got := (Period{Days: 7}).AddTo(anchor, 2, loc).Format(time.DateOnly); got != "2026-02-14" {
		t.Errorf("P7D × 2 = %s", got)
	}
}

func TestPeriod_Divides(t *testing.T) {
	for _, c := range []struct {
		per, total string
		want       bool
	}{
		{"P1M", "P1M", true}, {"P1M", "P1Y", true}, {"P3M", "P1Y", true}, {"P1M", "P3M", true},
		{"P7D", "P28D", true}, {"P1W", "P2W", true}, {"P1M15D", "P1M15D", true},
		{"P7D", "P1M", false}, {"P5M", "P1Y", false}, {"P1M", "P30D", false}, {"P1Y", "P1M", false}, {"P10D", "P1M15D", false},
	} {
		per, _ := ParsePeriod(c.per)
		total, _ := ParsePeriod(c.total)
		if got := per.Divides(total); got != c.want {
			t.Errorf("%s divides %s = %v, want %v", c.per, c.total, got, c.want)
		}
	}
}

func TestMultiply(t *testing.T) {
	for _, c := range []struct {
		a, b int64
		want int64
		ok   bool
	}{
		{5800, 3, 17400, true}, {0, 100, 0, true}, {1 << 31, 1 << 31, 1 << 62, true},
		{1<<31 + 1, 1 << 31, 0, false}, {-1, 2, 0, false}, {1 << 62, 4, 0, false},
	} {
		if got, ok := multiply(c.a, c.b); got != c.want || ok != c.ok {
			t.Errorf("multiply(%d, %d) = %d %v, want %d %v", c.a, c.b, got, ok, c.want, c.ok)
		}
	}
}
