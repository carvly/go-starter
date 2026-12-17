package domain

import (
	"cmp"
	"slices"
	"time"
)

// Term 是一份会员卡时长：一笔订单（会员卡）或一次授予（免费试用、兑换码、运营发放、补偿、业务发放）给的“级别 + 时长”。
// 它只存不变的事实（级别、来源、件数 × 时长、原始发放时刻、收回状态）；放在时间线的哪里（Segment）是放置的结果，还剩多少
// 也只由时段推导（见 statusOf），一个事实只有一个来源：
//   - 原始长度是第一次开始时按日历算出的长度：第一段的起点 + Duration × Count（Period.AddTo），没开始过时从放置起点算，
//     所以一个月是日历上的一个月；已开始的时段起点不会再改，原始长度不需要存；
//   - 已用是各段已开始部分（截到 now）之和，剩余 = 原始 − 已用。
type Term struct {
	ID         string
	UserID     string
	Level      int
	SourceType SourceType
	SourceID   string
	// GrantedAt 是原始发放时刻：同级按它排队，被打断后保留。
	GrantedAt time.Time
	Duration  string
	Count     int64
	// RevokedAt 不为空表示已收回（全额退款、后台收回、作废兑换码批次），不再放置。
	RevokedAt *time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Segment 是时间线上的一段：会员卡时长的放置结果（TermID 不为空），或订阅按渠道状态投影的访问时段（SourceType 是
// subscription，ProductID 是订阅商品）。已经过去的部分不改：截断把 EndsAt 改到不早于当前时刻，还没开始的直接删除。
type Segment struct {
	ID         string
	UserID     string
	Level      int
	SourceType SourceType
	SourceID   string
	TermID     string
	ProductID  string
	StartsAt   time.Time
	EndsAt     time.Time
	CreatedAt  time.Time
}

func (s *Segment) covers(t time.Time) bool { return !t.Before(s.StartsAt) && t.Before(s.EndsAt) }

// started 是“已开始”：starts_at 早于这次重排取的 now。
func (s *Segment) started(now time.Time) bool { return s.StartsAt.Before(now) }

// MembershipState 是用户当前级别的快照：读接口直接读它，级别变化时发布 billing_membership_changed。
type MembershipState struct {
	UserID string
	Level  int
	// ValidUntil 是在没有新数据的情况下，级别最晚到什么时候会变；定时任务据此重排。为空表示不会因时间而变。
	ValidUntil *time.Time
	// Version 在 Level 每次变化时加 1。
	Version   int64
	UpdatedAt time.Time
}

// levelAt 是 t 时刻的级别：覆盖 t 的时段里最高的级别（按 cap 截到最高登记级别），没有时为 0。
func levelAt(segs []*Segment, t time.Time, maxLevel int) int {
	level := 0
	for _, s := range segs {
		if s.covers(t) {
			level = max(level, min(s.Level, maxLevel))
		}
	}
	return level
}

// nextChange 是 now 之后级别第一次变化的时刻；之后不会再变时返回 nil。
func nextChange(segs []*Segment, now time.Time, maxLevel int) *time.Time {
	var points []time.Time
	for _, s := range segs {
		if s.StartsAt.After(now) {
			points = append(points, s.StartsAt)
		}
		if s.EndsAt.After(now) {
			points = append(points, s.EndsAt)
		}
	}
	slices.SortFunc(points, func(a, b time.Time) int { return a.Compare(b) })
	current := levelAt(segs, now, maxLevel)
	for _, p := range points {
		if levelAt(segs, p, maxLevel) != current {
			return &p
		}
	}
	return nil
}

// timeline 是一个用户放置所需的全部事实：没收回的时长、它们的时段，和订阅的时段。
type timeline struct {
	terms []*Term
	cards []*Segment
	subs  []*Segment
}

// segmentsByTerm 是每份时长的卡时段。
func (tl timeline) segmentsByTerm() map[string][]*Segment {
	out := map[string][]*Segment{}
	for _, s := range tl.cards {
		out[s.TermID] = append(out[s.TermID], s)
	}
	return out
}

// termCut 是一段已开始、要让位的时段：截到 now，剩余部分（时段结束 − now）在同一次放置里重新排队。
type termCut struct {
	segment   *Segment
	remaining time.Duration
}

// placement 是一次放置的结果：要截断的时段、放置后全部还没开始的卡时段（starts_at 不早于 now）。
type placement struct {
	cuts    []termCut
	pending []*Segment
}

// termStatus 是放置前一份时长的状态。
type termStatus struct {
	term *Term
	// active 是覆盖 now 的已开始时段；queued 为 true 时这份时长等着放置，remaining 为空表示按 Duration × Count 从起点算。
	active    *Segment
	queued    bool
	remaining *time.Duration
}

// statusOf 按“生效中 / 开始过、还有剩余 / 没开始过 / 用完了”判断一份时长，只由已开始的时段推导（还没开始的时段会被重新
// 放置，不算）：
//   - 没有已开始的时段：没开始过，按 Duration × Count 从放置起点按日历算；
//   - 最近开始的时段覆盖 now：生效中；
//   - 其它：剩余 = 原始（第一段起点 + Duration × Count）− 已用（各段截到 now 的长度之和），大于 0 时等着放，否则用完了。
func statusOf(t *Term, segs []*Segment, now time.Time, loc *time.Location) (termStatus, error) {
	var first, last *Segment
	var used time.Duration
	for _, s := range segs {
		if !s.started(now) {
			continue
		}
		if first == nil || s.StartsAt.Before(first.StartsAt) {
			first = s
		}
		if last == nil || s.StartsAt.After(last.StartsAt) {
			last = s
		}
		end := s.EndsAt
		if end.After(now) {
			end = now
		}
		used += end.Sub(s.StartsAt)
	}
	switch {
	case first == nil:
		return termStatus{term: t, queued: true}, nil
	case last.EndsAt.After(now):
		return termStatus{term: t, active: last}, nil
	}
	original, err := originalEnd(t, first.StartsAt, loc)
	if err != nil {
		return termStatus{}, err
	}
	if left := original.Sub(first.StartsAt) - used; left > 0 {
		return termStatus{term: t, queued: true, remaining: &left}, nil
	}
	return termStatus{term: t}, nil
}

// originalEnd 是从 start 起按日历放下整份时长（Duration × Count）的结束时刻。
func originalEnd(t *Term, start time.Time, loc *time.Location) (time.Time, error) {
	p, err := ParsePeriod(t.Duration)
	if err != nil {
		return time.Time{}, err
	}
	return p.AddTo(start, int(t.Count), loc), nil
}

// remainingOf 是一份时长现在还剩多少，由时段推导（不变量 3）：生效中是时段结束 − now，开始过、等着放的是原始 − 已用，用完或
// 收回的是 0；没开始过的返回 nil（剩余就是 Duration × Count，开始时按日历算）。
func remainingOf(t *Term, segs []*Segment, now time.Time, loc *time.Location) (*time.Duration, error) {
	var left time.Duration
	if t.RevokedAt != nil {
		return &left, nil
	}
	st, err := statusOf(t, segs, now, loc)
	if err != nil {
		return nil, err
	}
	switch {
	case st.active != nil:
		left = st.active.EndsAt.Sub(now)
	case st.queued && st.remaining == nil:
		return nil, nil
	case st.queued:
		left = *st.remaining
	}
	return &left, nil
}

// usedUp 是没收回的时长已经用完：开始过，没有生效中的时段，也没有剩余。
func usedUp(t *Term, segs []*Segment, now time.Time, loc *time.Location) (bool, error) {
	if t.RevokedAt != nil {
		return false, nil
	}
	left, err := remainingOf(t, segs, now, loc)
	return left != nil && *left == 0, err
}

// place 是唯一的放置计算，是“时长 + 订阅时段 + now”的纯函数：
//  1. 卡按“级别从高到低，同级按原始发放时刻”排队，首尾相接；正在生效的那份是它所在级别的第一份；
//  2. 订阅不移动。有覆盖现在的订阅时，卡从这些订阅中最晚的访问结束开始放；没有时从现在开始放；
//  3. 已开始的卡只在两种情况下让位（截到 now，剩余部分回去排队）：被覆盖现在的订阅盖住；有一份级别更高、此刻就能开始的卡。
//
// maxLevel 是最高登记级别：业务减少级别后，更高的时长按它对待。
func place(tl timeline, now time.Time, loc *time.Location, maxLevel int) (placement, error) {
	bySegments := tl.segmentsByTerm()
	var cover *time.Time
	for _, s := range tl.subs {
		if s.covers(now) && (cover == nil || s.EndsAt.After(*cover)) {
			end := s.EndsAt
			cover = &end
		}
	}
	level := func(t *Term) int { return min(t.Level, maxLevel) }
	var out placement
	var active, queue []termStatus
	for _, t := range tl.terms {
		if t.RevokedAt != nil {
			continue
		}
		st, err := statusOf(t, bySegments[t.ID], now, loc)
		if err != nil {
			return placement{}, err
		}
		switch {
		case st.active != nil:
			active = append(active, st)
		case st.queued:
			queue = append(queue, st)
		}
	}
	// 生效中的卡至多一份（不变量 1）；数据不一致时留下级别最高、发放最早的一份，其余让位。
	slices.SortFunc(active, func(a, b termStatus) int { return compareTerms(a.term, b.term, level) })
	var keeper *Segment
	topQueued := 0
	for _, st := range queue {
		topQueued = max(topQueued, level(st.term))
	}
	for i, st := range active {
		if i == 0 && cover == nil && level(st.term) >= topQueued {
			keeper = st.active
			continue
		}
		remaining := st.active.EndsAt.Sub(now)
		out.cuts = append(out.cuts, termCut{segment: st.active, remaining: remaining})
		queue = append(queue, termStatus{term: st.term, queued: true, remaining: &remaining})
	}
	slices.SortFunc(queue, func(a, b termStatus) int { return compareTerms(a.term, b.term, level) })
	cursor := now
	switch {
	case cover != nil:
		cursor = *cover
	case keeper != nil:
		cursor = keeper.EndsAt
	}
	for _, st := range queue {
		end := cursor
		if st.remaining != nil {
			end = cursor.Add(*st.remaining)
		} else {
			p, err := ParsePeriod(st.term.Duration)
			if err != nil {
				return placement{}, err
			}
			end = p.AddTo(cursor, int(st.term.Count), loc)
		}
		if !end.After(cursor) {
			continue
		}
		out.pending = append(out.pending, &Segment{
			UserID: st.term.UserID, Level: st.term.Level, SourceType: st.term.SourceType, SourceID: st.term.SourceID,
			TermID: st.term.ID, StartsAt: cursor, EndsAt: end,
		})
		cursor = end
	}
	return out, nil
}

// compareTerms 是排队的先后：级别从高到低，同级按原始发放时刻，再按 ID。
func compareTerms(a, b *Term, level func(*Term) int) int {
	return cmp.Or(cmp.Compare(level(b), level(a)), a.GrantedAt.Compare(b.GrantedAt), cmp.Compare(a.ID, b.ID))
}

// apply 是放置后的完整时间线（不写库）：截断已应用，还没开始的卡时段换成放置结果。读路径和快照都用它。
func (p placement) apply(tl timeline, now time.Time) []*Segment {
	cut := map[*Segment]bool{}
	for _, c := range p.cuts {
		cut[c.segment] = true
	}
	out := make([]*Segment, 0, len(tl.cards)+len(tl.subs)+len(p.pending))
	for _, s := range tl.cards {
		switch {
		case !s.started(now):
			continue
		case cut[s]:
			c := *s
			c.EndsAt = now
			out = append(out, &c)
		default:
			out = append(out, s)
		}
	}
	out = append(out, tl.subs...)
	return append(out, p.pending...)
}
