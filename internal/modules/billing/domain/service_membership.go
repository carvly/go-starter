package domain

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"app.local/internal/kit/logctx"
	"app.local/internal/modules/billing/events"
)

// cause 是一次重排的起因：写进变动记录，Reason 写进 MembershipChanged（为空时按级别升降取 started 或 expired）。
type cause struct {
	Cause   ChangeCause
	CauseID string
	Reason  string
}

// loadTimeline 读出用户放置所需的全部事实：没收回的时长和全部时段。
func (s *Service) loadTimeline(ctx context.Context, userID string) (timeline, error) {
	terms, err := s.memberships.TermsByUser(ctx, userID)
	if err != nil {
		return timeline{}, err
	}
	segs, err := s.memberships.Segments(ctx, userID)
	if err != nil {
		return timeline{}, err
	}
	var tl timeline
	for _, t := range terms {
		if t.RevokedAt == nil {
			tl.terms = append(tl.terms, t)
		}
	}
	revoked := map[string]bool{}
	for _, t := range terms {
		if t.RevokedAt != nil {
			revoked[t.ID] = true
		}
	}
	for _, seg := range segs {
		switch {
		case seg.SourceType == SourceSubscription:
			tl.subs = append(tl.subs, seg)
		case !revoked[seg.TermID]:
			tl.cards = append(tl.cards, seg)
		}
	}
	return tl, nil
}

// currentTimeline 是 now 时用户的完整时间线：在内存里跑一遍放置（不写库）。读路径、判断和注销确认都用它，所以定时任务
// 处理到期快照前后读到的结果一致。
func (s *Service) currentTimeline(ctx context.Context, userID string, now time.Time) (timeline, []*Segment, error) {
	tl, err := s.loadTimeline(ctx, userID)
	if err != nil {
		return timeline{}, nil, err
	}
	pl, err := place(tl, now, s.cfg.Location, s.maxLevel())
	if err != nil {
		return timeline{}, nil, err
	}
	return tl, pl.apply(tl, now), nil
}

// rearrange 是唯一的重排：所有改动（入账、领试用、兑换、发放、收回、订阅投影、到期快照）都在同一事务里先 LockUser，
// 改完事实再调它。它截断要让位的已开始时段，把还没开始的卡时段换成放置结果（截断的剩余部分在同一次放置里成为一段还没
// 开始的时段，剩余量只由时段表示）；前后没有变化时不写库、不发事件。级别变了在同一事务里发布 MembershipChanged。返回
// 放置后的完整时间线。
func (s *Service) rearrange(ctx context.Context, userID string, now time.Time, c cause) ([]*Segment, error) {
	tl, err := s.loadTimeline(ctx, userID)
	if err != nil {
		return nil, err
	}
	pl, err := place(tl, now, s.cfg.Location, s.maxLevel())
	if err != nil {
		return nil, err
	}
	terms := map[string]*Term{}
	for _, t := range tl.terms {
		terms[t.ID] = t
	}
	var changes []*MembershipChange
	for _, cut := range pl.cuts {
		seg, t := cut.segment, terms[cut.segment.TermID]
		if err := s.memberships.EndSegment(ctx, seg.ID, now); err != nil {
			return nil, err
		}
		remaining, at := cut.remaining, now
		changes = append(changes, s.change(t, ChangeCut, c, segmentPosition(seg), TermPosition{StartsAt: &seg.StartsAt, EndsAt: &at, Remaining: &remaining}))
	}
	type key struct {
		term       string
		start, end int64
	}
	keyOf := func(seg *Segment) key { return key{seg.TermID, seg.StartsAt.UnixMicro(), seg.EndsAt.UnixMicro()} }
	kept := map[key]*Segment{}
	for _, seg := range tl.cards {
		if !seg.started(now) {
			kept[keyOf(seg)] = seg
		}
	}
	for i, seg := range pl.pending {
		if old, ok := kept[keyOf(seg)]; ok {
			pl.pending[i] = old
			delete(kept, keyOf(seg))
			continue
		}
		seg.ID, seg.CreatedAt = newID(), now
		if err := s.memberships.InsertSegment(ctx, seg); err != nil {
			return nil, err
		}
	}
	for _, seg := range kept {
		if err := s.memberships.DeleteSegment(ctx, seg.ID); err != nil {
			return nil, err
		}
	}
	segs := pl.apply(tl, now)
	if err := s.refreshState(ctx, userID, segs, now, c.Reason); err != nil {
		return nil, err
	}
	if len(changes) > 0 {
		if err := s.memberships.CreateChanges(ctx, changes); err != nil {
			return nil, err
		}
	}
	return segs, nil
}

// refreshState 按放置后的时间线刷新快照，级别变化时版本加 1 并在同一事务里发布事件。
func (s *Service) refreshState(ctx context.Context, userID string, segs []*Segment, now time.Time, reason string) error {
	st, err := s.memberships.LockState(ctx, userID)
	if err != nil {
		return err
	}
	level, until := levelAt(segs, now, s.maxLevel()), nextChange(segs, now, s.maxLevel())
	if level == st.Level && equalTime(until, st.ValidUntil) {
		return nil
	}
	prev := st.Level
	if reason == "" {
		reason = events.ReasonExpired
		if level > prev {
			reason = events.ReasonStarted
		}
	}
	st.ValidUntil = until
	if level != prev {
		st.Level = level
		st.Version++
	}
	if err := s.memberships.SaveState(ctx, st); err != nil {
		return err
	}
	if level == prev {
		return nil
	}
	return s.publisher.PublishMembershipChanged(ctx, events.MembershipChanged{
		UserID: userID, Level: level, PreviousLevel: prev, ValidUntil: until, Version: st.Version, Reason: reason, OccurredAt: now,
	})
}

func (s *Service) change(t *Term, kind ChangeKind, c cause, before, after TermPosition) *MembershipChange {
	return &MembershipChange{
		ID: newID(), UserID: t.UserID, TermID: t.ID, SourceType: t.SourceType, SourceID: t.SourceID, Level: t.Level,
		Kind: kind, Cause: c.Cause, CauseID: c.CauseID, Before: before, After: after,
	}
}

func segmentPosition(seg *Segment) TermPosition {
	if seg == nil {
		return TermPosition{}
	}
	start, end := seg.StartsAt, seg.EndsAt
	return TermPosition{StartsAt: &start, EndsAt: &end}
}

// addTerm 写入一份新的时长并重排，记一条 added。调用方已经 LockUser，并且已经用同一个 now 判断过能不能发起。
func (s *Service) addTerm(ctx context.Context, t *Term, now time.Time, c cause) error {
	t.ID, t.GrantedAt = newID(), now
	if err := s.memberships.CreateTerm(ctx, t); err != nil {
		return err
	}
	segs, err := s.rearrange(ctx, t.UserID, now, c)
	if err != nil {
		return err
	}
	var placed *Segment
	for _, seg := range segs {
		if seg.TermID == t.ID {
			placed = seg
		}
	}
	return s.memberships.CreateChanges(ctx, []*MembershipChange{s.change(t, ChangeAdded, c, TermPosition{}, segmentPosition(placed))})
}

// revokeTerm 收回来源的时长：生效中的截到 now，排队的删除，之后重排让后面的接上。没有时长、已经收回过、已经用完的什么也
// 不做：用完的时长收回不改变会员，不记收回也不留变动。调用方已经 LockUser。
func (s *Service) revokeTerm(ctx context.Context, sourceType SourceType, sourceID string, now time.Time, c cause) error {
	t, err := s.memberships.TermBySource(ctx, sourceType, sourceID)
	if err != nil || t.RevokedAt != nil {
		return ignoreNotFound(err, ErrTermNotFound)
	}
	segs, err := s.memberships.SegmentsBySource(ctx, sourceType, sourceID)
	if err != nil {
		return err
	}
	if used, err := usedUp(t, segs, now, s.cfg.Location); err != nil || used {
		return err
	}
	var before *Segment
	for _, seg := range segs {
		switch {
		case !seg.started(now):
			before = seg
			err = s.memberships.DeleteSegment(ctx, seg.ID)
		case seg.EndsAt.After(now):
			before = seg
			err = s.memberships.EndSegment(ctx, seg.ID, now)
		}
		if err != nil {
			return err
		}
	}
	at := now
	t.RevokedAt = &at
	if err := s.memberships.SaveTerm(ctx, t); err != nil {
		return err
	}
	after := TermPosition{}
	if before != nil && before.started(now) {
		after = TermPosition{StartsAt: &before.StartsAt, EndsAt: &at}
	}
	if err := s.memberships.CreateChanges(ctx, []*MembershipChange{s.change(t, ChangeRevoked, c, segmentPosition(before), after)}); err != nil {
		return err
	}
	_, err = s.rearrange(ctx, t.UserID, now, c)
	return err
}

func ignoreNotFound(err, notFound error) error {
	if errors.Is(err, notFound) {
		return nil
	}
	return err
}

func equalTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// RefreshDueMemberships 重排 ValidUntil 已到的快照：只因时间流逝而变化的（卡到期、订阅访问结束后排队的卡接上）没有别的
// 事务会触发它，由定时任务调用。每个用户一个事务，和其它入口一样先 LockUser 再 LockState；按 sweep 的做法跳过失败的。
func (s *Service) RefreshDueMemberships(ctx context.Context) (int, error) {
	due, err := s.memberships.DueStates(ctx, s.now(), dueBatch)
	if err != nil {
		return 0, err
	}
	return sweep(ctx, due, func(ctx context.Context, st *MembershipState) error {
		err := s.uow.Run(ctx, func(ctx context.Context) error {
			if err := s.memberships.LockUser(ctx, st.UserID); err != nil {
				return err
			}
			_, err := s.rearrange(ctx, st.UserID, s.now(), cause{Cause: CauseExpiry})
			return err
		})
		if err != nil {
			s.log().ErrorContext(logctx.WithUserID(ctx, st.UserID), "billing: rearrange due membership failed", slog.Any("error", err))
		}
		return err
	})
}

// Level 是用户现在的会员级别，没有会员是 0。读快照；快照的 ValidUntil 已过而定时任务还没处理的，在内存里跑同一个放置
// 现算（不写库），所以定时任务前后读到的一致。业务按自己的产品规则判断（level >= 2）。
func (s *Service) Level(ctx context.Context, userID string) (int, error) {
	st, err := s.memberships.State(ctx, userID)
	if err != nil {
		return 0, err
	}
	now := s.now()
	if st.ValidUntil == nil || st.ValidUntil.After(now) {
		return min(st.Level, s.maxLevel()), nil
	}
	_, segs, err := s.currentTimeline(ctx, userID, now)
	if err != nil {
		return 0, err
	}
	return levelAt(segs, now, s.maxLevel()), nil
}

// IsMember 报告用户现在是不是会员（任一级别都算）：前台 server 按它检查 spec 里声明了 member 的操作，与 Level 同一份计算。
func (s *Service) IsMember(ctx context.Context, userID string) (bool, error) {
	level, err := s.Level(ctx, userID)
	return level > 0, err
}

// HasPaid 报告用户有没有付款成功过（有一笔已支付的订单，后来退款了也算；兑换、试用、员工发放不算）。资格规则用它
// 判断首单、老用户等，"谁算新用户"这类策略由业务决定。
func (s *Service) HasPaid(ctx context.Context, userID string) (bool, error) {
	return s.orders.HasPaid(ctx, userID)
}

// QueuedTerm 是一份排队中的时长：放置后的位置和剩余时长；WaitingFor 是它在等什么（subscription 等订阅结束，membership
// 等前面的会员时长用完）。Remaining 是开始过的时长剩下的部分（由时段推导），没开始过的为空（剩余就是 Duration × Count）。
type QueuedTerm struct {
	Term       *Term
	Remaining  *time.Duration
	StartsAt   time.Time
	EndsAt     time.Time
	WaitingFor string
}

// 排队的时长在等什么。
const (
	WaitingForSubscription = "subscription"
	WaitingForMembership   = "membership"
)

// Membership 是用户现在的会员：级别、它保持到什么时候、正在生效的时段、排队的时长和订阅摘要。前台和后台用户详情共用。
type Membership struct {
	Level      int
	ValidUntil *time.Time
	// Current 是覆盖现在的时段（卡至多一份；多个订阅可能重叠）。
	Current []*Segment
	Queued  []QueuedTerm
	// Subscriptions 是“有订阅”的那些：active、grace、on_hold，没有删除的。
	Subscriptions []*Subscription
}

// Membership 读出用户现在的会员（不写库，在内存里放置）。
func (s *Service) Membership(ctx context.Context, userID string) (*Membership, error) {
	now := s.now()
	tl, segs, err := s.currentTimeline(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	subs, err := s.subscriptions.SubscriptionsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	m := &Membership{Level: levelAt(segs, now, s.maxLevel()), ValidUntil: nextChange(segs, now, s.maxLevel()), Current: []*Segment{}, Queued: []QueuedTerm{}, Subscriptions: []*Subscription{}}
	for _, sub := range subs {
		if sub.holds() {
			m.Subscriptions = append(m.Subscriptions, sub)
		}
	}
	terms := map[string]*Term{}
	for _, t := range tl.terms {
		terms[t.ID] = t
	}
	termSegs := tl.segmentsByTerm()
	covered := false
	for _, seg := range segs {
		if seg.covers(now) {
			m.Current = append(m.Current, seg)
			covered = covered || seg.SourceType == SourceSubscription
		}
	}
	for _, seg := range segs {
		if seg.TermID == "" || seg.covers(now) || !seg.EndsAt.After(now) {
			continue
		}
		waiting := WaitingForMembership
		if covered {
			waiting = WaitingForSubscription
		}
		t := terms[seg.TermID]
		left, err := remainingOf(t, termSegs[t.ID], now, s.cfg.Location)
		if err != nil {
			return nil, err
		}
		m.Queued = append(m.Queued, QueuedTerm{Term: t, Remaining: left, StartsAt: seg.StartsAt, EndsAt: seg.EndsAt, WaitingFor: waiting})
	}
	slices.SortFunc(m.Queued, func(a, b QueuedTerm) int { return a.StartsAt.Compare(b.StartsAt) })
	return m, nil
}

// MembershipRemaining 报告用户有没有还没用完的付费会员卡时长（正在生效或排队），只算付费订单的，不算试用和各种授予。
// 注销前要用户确认放弃（经组合根适配成 user 的注销前置检查）。
func (s *Service) MembershipRemaining(ctx context.Context, userID string) (bool, error) {
	now := s.now()
	_, segs, err := s.currentTimeline(ctx, userID, now)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(segs, func(seg *Segment) bool {
		return seg.SourceType == SourceOrder && seg.EndsAt.After(now)
	}), nil
}
