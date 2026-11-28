package domain

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Period 是只含年、月、周、日的 ISO 8601 时长（P1M、P1Y、P7D、P1Y6M）：计费周期、额度周期、有效期都用它。
// 不支持时分秒：权益按日历计算，"一个月"不是固定秒数。
type Period struct {
	Years, Months, Days int
}

// ParsePeriod 解析 PnYnMnWnD；至少有一项，每项大于 0。
func ParsePeriod(s string) (Period, error) {
	if len(s) < 3 || s[0] != 'P' {
		return Period{}, fmt.Errorf("period %q: must look like P1M, P1Y or P7D", s)
	}
	var p Period
	rest := s[1:]
	seen := ""
	for rest != "" {
		i := 0
		for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
			i++
		}
		if i == 0 || i == len(rest) {
			return Period{}, fmt.Errorf("period %q: must look like P1M, P1Y or P7D", s)
		}
		n, err := strconv.Atoi(rest[:i])
		if err != nil || n <= 0 || n > 1000 {
			return Period{}, fmt.Errorf("period %q: each part must be between 1 and 1000", s)
		}
		unit := rest[i]
		order := "YMWD"
		pos := strings.IndexByte(order, unit)
		if pos < 0 || strings.IndexByte(seen, unit) >= 0 || (seen != "" && strings.IndexByte(order, seen[len(seen)-1]) > pos) {
			return Period{}, fmt.Errorf("period %q: units must be Y, M, W, D in this order, each at most once", s)
		}
		seen += string(unit)
		switch unit {
		case 'Y':
			p.Years = n
		case 'M':
			p.Months = n
		case 'W':
			p.Days += n * 7
		case 'D':
			p.Days += n
		}
		rest = rest[i+1:]
	}
	return p, nil
}

func (p Period) String() string {
	s := "P"
	if p.Years > 0 {
		s += strconv.Itoa(p.Years) + "Y"
	}
	if p.Months > 0 {
		s += strconv.Itoa(p.Months) + "M"
	}
	if p.Days > 0 {
		s += strconv.Itoa(p.Days) + "D"
	}
	return s
}

// AddTo 返回从 anchor 起 n 个周期之后的时刻，在 loc 的日历上计算。月份按锚点日对齐：锚点是 31 日时，没有 31 日的
// 月份取当月最后一天，下个有 31 日的月份又回到 31 日（总是从锚点算，不从上一次的结果累加，所以不会漂移）。
func (p Period) AddTo(anchor time.Time, n int, loc *time.Location) time.Time {
	a := anchor.In(loc)
	months := (p.Years*12 + p.Months) * n
	y, m := a.Year(), int(a.Month())-1+months
	y += m / 12
	m %= 12
	if m < 0 {
		m += 12
		y--
	}
	day := min(a.Day(), daysIn(y, time.Month(m+1), loc))
	t := time.Date(y, time.Month(m+1), day, a.Hour(), a.Minute(), a.Second(), a.Nanosecond(), loc)
	return t.AddDate(0, 0, p.Days*n)
}

func daysIn(year int, month time.Month, loc *time.Location) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, loc).Day()
}

// Divides 报告 total 能不能被 p 等分：两者同为按月计（年、月）或同为按天计（周、日），并且 total 是 p 的整数倍。
// 按月计的时长按锚点日对齐计算，按天计的是固定天数，两类混在一起没有确定的整数倍关系。
func (p Period) Divides(total Period) bool {
	pm, tm := p.Years*12+p.Months, total.Years*12+total.Months
	switch {
	case p.Days == 0 && total.Days == 0 && pm > 0:
		return tm%pm == 0
	case pm == 0 && tm == 0 && p.Days > 0:
		return total.Days%p.Days == 0
	}
	return p == total
}
