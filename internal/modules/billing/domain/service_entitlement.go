package domain

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"app.local/internal/kit/logctx"
	"app.local/internal/modules/billing/events"
)

// fulfill 按商品的 grants 给来源的用户发放权益，必须在产生来源的同一个事务里调用（订单改为 paid）。发放只读商品的
// grants、来源的件数和时间，不读金额和优惠：权益只由商品决定。
//
// 订阅和月卡的档位、功能开关、周期额度用同一段时长：同档位首尾相接，不同档位并行。每张卡有自己的发放计划，从这张卡的开始
// 时刻起算、在它结束时结束；计费周期是额度周期的整数倍（Product.validate），所以最后一个周期正好在卡结束时结束，接着的下一张
// 卡从这一刻开始发，中间没有空档。
func (s *Service) fulfill(ctx context.Context, src Source, p *Product) error {
	now := s.now()
	keys := entitlementKeys(p)
	// 先按固定顺序锁住要碰的全部权益，再读时段、算起止时间：同一用户并发入账同档位的卡时，后一笔要看到前一笔的时段才能
	// 接在它后面；固定顺序避免两件商品以相反顺序加锁而死锁。
	for _, k := range keys {
		if _, err := s.entitlements.LockState(ctx, src.UserID, k.typ, k.name); err != nil {
			return err
		}
	}
	start, end := now, (*time.Time)(nil)
	if p.Kind.timed() {
		group, level, _ := p.Tier()
		var err error
		if start, end, err = s.chainedWindow(ctx, src, EntitlementTier, group, level, p.Period, now); err != nil {
			return fmt.Errorf("billing: product %s: %w", p.Code, err)
		}
	}
	for _, g := range p.Grants {
		switch g.Type {
		case GrantTier:
			if err := s.insertSegment(ctx, src, EntitlementTier, g.Group, g.Level, start, end); err != nil {
				return err
			}
		case GrantFeature:
			fStart, fEnd := start, end
			if g.Duration != "" {
				var err error
				if fStart, fEnd, err = s.chainedWindow(ctx, src, EntitlementFeature, g.Key, 1, g.Duration, now); err != nil {
					return fmt.Errorf("billing: product %s feature %s: %w", p.Code, g.Key, err)
				}
			}
			if err := s.insertSegment(ctx, src, EntitlementFeature, g.Key, 1, fStart, fEnd); err != nil {
				return err
			}
		case GrantQuota:
			if g.Per != "" {
				if err := s.startAllowance(ctx, src, g, start, *end, now); err != nil {
					return err
				}
				continue
			}
			if err := s.grantOneTimeQuota(ctx, src, g, now); err != nil {
				return err
			}
		}
	}
	for _, k := range keys {
		if err := s.refreshEntitlement(ctx, src.UserID, k.typ, k.name, events.ReasonPurchase); err != nil {
			return err
		}
	}
	return nil
}

// chainedWindow 算一段带时长的权益的起止时间：接在同级已有时段之后（chainStart），时长是 period × 件数。调用方已经锁住
// 这项权益（LockState），读到的时段包括并发入账已经提交的。
func (s *Service) chainedWindow(ctx context.Context, src Source, typ, name string, level int, period string, now time.Time) (time.Time, *time.Time, error) {
	d, err := ParsePeriod(period)
	if err != nil {
		return time.Time{}, nil, fmt.Errorf("invalid period: %w", err)
	}
	segs, err := s.entitlements.Segments(ctx, src.UserID, typ, name)
	if err != nil {
		return time.Time{}, nil, err
	}
	start := chainStart(segs, level, now)
	end := d.AddTo(start, int(src.Quantity), s.cfg.Location)
	return start, &end, nil
}

// entitlementKeys 是商品会写时段的权益（档位组、功能开关），按种类、名字排序、去重。
func entitlementKeys(p *Product) []entitlementKey {
	var keys []entitlementKey
	for _, g := range p.Grants {
		switch g.Type {
		case GrantTier:
			keys = append(keys, entitlementKey{EntitlementTier, g.Group})
		case GrantFeature:
			keys = append(keys, entitlementKey{EntitlementFeature, g.Key})
		}
	}
	slices.SortFunc(keys, func(a, b entitlementKey) int { return cmp.Or(cmp.Compare(a.typ, b.typ), cmp.Compare(a.name, b.name)) })
	return slices.Compact(keys)
}

type entitlementKey struct{ typ, name string }

func (s *Service) insertSegment(ctx context.Context, src Source, typ, name string, level int, start time.Time, end *time.Time) error {
	return s.entitlements.InsertSegment(ctx, &Segment{
		ID: newID(), UserID: src.UserID, Type: typ, Name: name, Level: level,
		SourceType: src.Type, SourceID: src.ID, StartsAt: start, EndsAt: end,
	})
}

// startAllowance 为一张卡的周期额度建发放计划，时间范围与这张卡的档位时段相同；已经开始的立即发放第一个周期。
func (s *Service) startAllowance(ctx context.Context, src Source, g Grant, start, end, now time.Time) error {
	a := &Allowance{
		ID: newID(), UserID: src.UserID, Key: g.Key, Amount: g.Amount, Per: g.Per,
		SourceType: src.Type, SourceID: src.ID, AnchorAt: start, NextAt: start, EndsAt: end,
	}
	if err := s.quota.CreateAllowance(ctx, a); err != nil {
		return err
	}
	if start.After(now) {
		return nil
	}
	return s.issueAllowance(ctx, a.ID)
}

func (s *Service) grantOneTimeQuota(ctx context.Context, src Source, g Grant, now time.Time) error {
	amount, ok := multiply(g.Amount, src.Quantity)
	if !ok {
		return fmt.Errorf("billing: quota amount overflows for %s %s", src.Type, src.ID)
	}
	b := &Bucket{
		ID: newID(), UserID: src.UserID, Key: g.Key, Kind: g.Kind,
		SourceType: src.Type, SourceID: src.ID,
		Granted: amount, Remaining: amount, StartsAt: now,
	}
	if g.ValidFor != "" {
		d, err := ParsePeriod(g.ValidFor)
		if err != nil {
			return fmt.Errorf("billing: invalid valid_for on grant %s: %w", g.Key, err)
		}
		e := d.AddTo(now, 1, s.cfg.Location)
		b.ExpiresAt = &e
	}
	return s.addBucket(ctx, b)
}

// refreshEntitlement 重新计算 (用户, 种类, 名字) 的快照，有效级别变化时版本加 1 并在同一事务里发布事件。必须在改动时段
// 的同一个事务里调用；快照行锁让同一权益的重新计算排队，后一个读到前一个已提交的时段。reason 为空表示只因时间流逝而变，
// 按级别升降取 started 或 expired。
func (s *Service) refreshEntitlement(ctx context.Context, userID, typ, name, reason string) error {
	st, err := s.entitlements.LockState(ctx, userID, typ, name)
	if err != nil {
		return err
	}
	segs, err := s.entitlements.Segments(ctx, userID, typ, name)
	if err != nil {
		return err
	}
	now := s.now()
	level, until := effectiveAt(segs, now)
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
	if err := s.entitlements.SaveState(ctx, st); err != nil {
		return err
	}
	if level == prev {
		return nil
	}
	return s.publisher.PublishEntitlementChanged(ctx, events.EntitlementChanged{
		UserID: userID, Type: typ, Name: name, Level: level, PreviousLevel: prev,
		ValidUntil: until, Version: st.Version, Reason: reason, OccurredAt: now,
	})
}

func equalTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// RefreshDueEntitlements 重新计算 ValidUntil 已到的快照：只因时间流逝而变化的权益（月卡到期）没有事务会触发它，
// 由定时任务调用。每个快照一个事务，按 sweep 的做法跳过失败的快照。
func (s *Service) RefreshDueEntitlements(ctx context.Context) (int, error) {
	due, err := s.entitlements.DueStates(ctx, s.now(), dueBatch)
	if err != nil {
		return 0, err
	}
	return sweep(ctx, due, func(ctx context.Context, st *EntitlementState) error {
		err := s.uow.Run(ctx, func(ctx context.Context) error {
			return s.refreshEntitlement(ctx, st.UserID, st.Type, st.Name, "")
		})
		if err != nil {
			s.log().ErrorContext(logctx.WithUserID(ctx, st.UserID), "billing: refresh entitlement failed",
				slog.String("type", st.Type), slog.String("name", st.Name), slog.Any("error", err))
		}
		return err
	})
}

// Entitlement 是读接口返回的一项当前权益。
type Entitlement struct {
	Type       string
	Name       string
	Level      int
	ValidUntil *time.Time
}

// Entitlements 是用户当前有效的档位和功能开关（级别大于 0 的）。读快照；ValidUntil 已过而定时任务还没处理的，按时段
// 现算，不写快照（读接口不写库）。
func (s *Service) Entitlements(ctx context.Context, userID string) ([]Entitlement, error) {
	states, err := s.entitlements.States(ctx, userID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]Entitlement, 0, len(states))
	for _, st := range states {
		e := Entitlement{Type: st.Type, Name: st.Name, Level: st.Level, ValidUntil: st.ValidUntil}
		if st.ValidUntil != nil && !st.ValidUntil.After(now) {
			segs, err := s.entitlements.Segments(ctx, userID, st.Type, st.Name)
			if err != nil {
				return nil, err
			}
			e.Level, e.ValidUntil = effectiveAt(segs, now)
		}
		if e.Level > 0 {
			out = append(out, e)
		}
	}
	return out, nil
}

// TierLevel 是用户当前在档位组里的级别，没有时为 0。
func (s *Service) TierLevel(ctx context.Context, userID, group string) (int, error) {
	es, err := s.Entitlements(ctx, userID)
	if err != nil {
		return 0, err
	}
	for _, e := range es {
		if e.Type == EntitlementTier && e.Name == group {
			return e.Level, nil
		}
	}
	return 0, nil
}
