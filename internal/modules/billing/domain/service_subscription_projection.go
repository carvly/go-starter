package domain

import (
	"context"
	"time"

	"app.local/internal/modules/billing/events"
)

// projectSubscription 把订阅的渠道状态投影成时间线上的订阅时段，再重排：订阅不移动，覆盖现在的订阅让已开始的卡截断、
// 剩余部分排到订阅的访问结束之后；订阅不再覆盖现在（on_hold、访问结束还没同步到续费、过期、撤销、退款）时排队的卡从现在
// 接上。规则只看订阅的两项事实：是否覆盖现在、访问结束（subscriptionAccessEnd）。必须在 LockUser 之后、同一事务里调用。
func (s *Service) projectSubscription(ctx context.Context, before, after *Subscription) error {
	if after.DeletedAt != nil {
		return nil
	}
	product, err := s.catalog.GetProduct(ctx, after.ProductID)
	if err != nil {
		return err
	}
	now := s.now()
	accessEnd := subscriptionAccessEnd(after, now)
	segments, err := s.memberships.SegmentsBySource(ctx, SourceSubscription, after.ID)
	if err != nil {
		return err
	}
	resets, err := s.subscriptionProjectionResets(ctx, before, after)
	if err != nil {
		return err
	}
	restore := before.ID != "" && before.Status == SubscriptionRevoked && after.Status != SubscriptionRevoked &&
		before.CurrentTransactionID == after.CurrentTransactionID
	switch {
	case before.ID == "":
		if err := s.insertSubscriptionSegment(ctx, after, product, after.CurrentPeriodStart, accessEnd); err != nil {
			return err
		}
	case len(resets) > 0:
		for i, reset := range resets {
			if err := s.closeSubscriptionSegments(ctx, segments, reset.PreviousEnd, reset.Start, now, before.Status != SubscriptionRevoked || i > 0); err != nil {
				return err
			}
			end := accessEnd
			if i+1 < len(resets) {
				end = resets[i+1].PreviousEnd
			}
			resetProduct, err := s.catalog.GetProduct(ctx, reset.ProductID)
			if err != nil {
				return err
			}
			if err := s.insertSubscriptionSegment(ctx, after, resetProduct, reset.Start, end); err != nil {
				return err
			}
			if segments, err = s.memberships.SegmentsBySource(ctx, SourceSubscription, after.ID); err != nil {
				return err
			}
		}
	case restore:
		if err := s.insertSubscriptionSegment(ctx, after, product, now, accessEnd); err != nil {
			return err
		}
	default:
		if latest := latestSegment(segments); latest != nil && latest.ProductID == after.ProductID {
			end := accessEnd
			switch {
			// 撤销只截短，不把已经过去的部分延长回来。
			case after.Status == SubscriptionRevoked && end.After(latest.EndsAt):
				end = latest.EndsAt
			// 截短最多截到现在：已经过去的部分（如 on_hold、过期前已经过了的宽限期）不改。
			case end.Before(latest.EndsAt) && end.Before(now) && latest.EndsAt.After(now):
				end = now
			case end.Before(latest.EndsAt) && end.Before(now):
				end = latest.EndsAt
			}
			if !latest.EndsAt.Equal(end) {
				if err := s.memberships.EndSegment(ctx, latest.ID, end); err != nil {
					return err
				}
			}
		}
	}
	reason := events.ReasonSubscription
	if after.Status == SubscriptionRevoked {
		reason = events.ReasonRevoked
	}
	_, err = s.rearrange(ctx, after.UserID, now, cause{Cause: CauseSubscription, CauseID: after.ID, Reason: reason})
	return err
}

// subscriptionAccessEnd 是订阅的访问结束：grace 时含宽限期，撤销时是现在，其余是当前周期结束。
func subscriptionAccessEnd(sub *Subscription, now time.Time) time.Time {
	switch sub.Status {
	case SubscriptionGrace:
		if sub.GraceUntil != nil && sub.GraceUntil.After(sub.CurrentPeriodEnd) {
			return *sub.GraceUntil
		}
	case SubscriptionRevoked:
		return now
	}
	return sub.CurrentPeriodEnd
}

func (s *Service) insertSubscriptionSegment(ctx context.Context, sub *Subscription, product *Product, start, end time.Time) error {
	if !end.After(start) {
		return nil
	}
	return s.memberships.InsertSegment(ctx, &Segment{
		ID: newID(), UserID: sub.UserID, Level: product.Level, SourceType: SourceSubscription, SourceID: sub.ID,
		ProductID: product.ID, StartsAt: start, EndsAt: end, CreatedAt: s.now(),
	})
}

// latestSegment 是订阅最近的一段（开始最晚，一样时取后建的）。
func latestSegment(segments []*Segment) *Segment {
	var latest *Segment
	for _, seg := range segments {
		if latest == nil || seg.StartsAt.After(latest.StartsAt) ||
			seg.StartsAt.Equal(latest.StartsAt) && (seg.CreatedAt.After(latest.CreatedAt) || seg.CreatedAt.Equal(latest.CreatedAt) && seg.ID > latest.ID) {
			latest = seg
		}
	}
	return latest
}

// closeSubscriptionSegments 让订阅的时段在 at 结束，下一段从 resume 开始：从 at 起才开始的删除，跨过 at 的截到 at；extend 时
// 最近的一段如果早于 at 结束（中间首尾相接的续费只同步到了最后一笔），延长到 at。中间有空档（resume 晚于 at）并且 at 已经
// 过去时只截到 now：已经过去的访问（如 on_hold 之前过了的宽限期）不改。
func (s *Service) closeSubscriptionSegments(ctx context.Context, segments []*Segment, at, resume, now time.Time, extend bool) error {
	cut := at
	if resume.After(at) && at.Before(now) {
		cut = now
	}
	latest := latestSegment(segments)
	for _, seg := range segments {
		var err error
		switch {
		case !seg.StartsAt.Before(cut):
			err = s.memberships.DeleteSegment(ctx, seg.ID)
		case seg.EndsAt.After(cut):
			err = s.memberships.EndSegment(ctx, seg.ID, cut)
		case extend && seg == latest && seg.EndsAt.Before(at):
			err = s.memberships.EndSegment(ctx, seg.ID, at)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// subscriptionReset 是订阅链换了一笔交易时要重新开始的一段：从 Start 起按 ProductID 的级别，前一段在 PreviousEnd 结束。
type subscriptionReset struct {
	Start       time.Time
	PreviousEnd time.Time
	ProductID   string
}

// subscriptionProjectionResets 按订阅的交易订单算出换交易时的各段：同一商品首尾相接的续费只延长，不重新开始；换商品
// （组内升降级）、有间隔、之前不是 active 时重新开始。
func (s *Service) subscriptionProjectionResets(ctx context.Context, before, after *Subscription) ([]subscriptionReset, error) {
	if before.ID == "" || before.CurrentTransactionID == after.CurrentTransactionID {
		return nil, nil
	}
	orders, err := s.orders.OrdersBySubscription(ctx, after.ID)
	if err != nil {
		return nil, err
	}
	start, current := -1, -1
	for i, order := range orders {
		if order.ChannelTxnID == before.CurrentTransactionID {
			start = i
		}
		if order.ChannelTxnID == after.CurrentTransactionID {
			current = i
		}
	}
	final := subscriptionReset{Start: after.CurrentPeriodStart, PreviousEnd: after.CurrentPeriodStart, ProductID: after.ProductID}
	if start < 0 || current < 0 || start >= current {
		return []subscriptionReset{final}, nil
	}
	var resets []subscriptionReset
	for i := start + 1; i <= current; i++ {
		previous, order := orders[i-1], orders[i]
		if previous.ProductID != order.ProductID || previous.PeriodEnd == nil || order.PeriodStart == nil || !previous.PeriodEnd.Equal(*order.PeriodStart) {
			previousEnd := *order.PeriodStart
			if previous.PeriodEnd != nil && previous.PeriodEnd.Before(previousEnd) {
				previousEnd = *previous.PeriodEnd
			}
			resets = append(resets, subscriptionReset{Start: *order.PeriodStart, PreviousEnd: previousEnd, ProductID: order.ProductID})
		}
	}
	if before.Status != SubscriptionActive && (len(resets) == 0 || resets[len(resets)-1].Start != after.CurrentPeriodStart) {
		resets = append(resets, final)
	}
	if len(resets) == 0 && before.ProductID != after.ProductID {
		resets = append(resets, final)
	}
	return resets, nil
}
