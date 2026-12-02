package domain

import (
	"context"
	"errors"
	"time"
)

func (s *Service) projectSubscription(ctx context.Context, before, after *Subscription, event *StoreEvent) error {
	if after.DeletedAt != nil {
		return nil
	}
	product, err := s.catalog.GetProduct(ctx, after.ProductID)
	if err != nil {
		return err
	}
	now := s.now()
	accessEnd := subscriptionAccessEnd(after, now)
	segments, err := s.entitlements.SegmentsBySource(ctx, SourceSubscription, after.ID)
	if err != nil {
		return err
	}
	allowances, err := s.quota.AllowancesBySource(ctx, SourceSubscription, after.ID)
	if err != nil {
		return err
	}
	collector := &reclaimCollector{}
	resets, err := s.subscriptionProjectionResets(ctx, before, after)
	if err != nil {
		return err
	}
	restore := before.ID != "" && before.Status == SubscriptionRevoked && after.Status != SubscriptionRevoked &&
		before.CurrentTransactionID == after.CurrentTransactionID
	switch {
	case before.ID == "":
		if err := s.insertSubscriptionSegments(ctx, after, product, after.CurrentPeriodStart, accessEnd); err != nil {
			return err
		}
		allowances, err = s.startSubscriptionAllowances(ctx, after, product, after.CurrentPeriodStart, after.CurrentPeriodEnd)
		if err != nil {
			return err
		}
	case len(resets) > 0:
		for i, reset := range resets {
			catchUp := i > 0 || before.Status == SubscriptionActive || before.Status == SubscriptionGrace
			previousProduct, err := s.catalog.GetProduct(ctx, reset.PreviousProductID)
			if err != nil {
				return err
			}
			if err := s.closeSubscriptionInterval(ctx, segments, allowances, previousProduct, reset.PreviousEnd, catchUp, collector); err != nil {
				return err
			}
			segmentEnd, allowanceEnd := accessEnd, after.CurrentPeriodEnd
			if i+1 < len(resets) {
				segmentEnd, allowanceEnd = resets[i+1].PreviousEnd, resets[i+1].PreviousEnd
			}
			resetProduct, err := s.catalog.GetProduct(ctx, reset.ProductID)
			if err != nil {
				return err
			}
			if err := s.insertSubscriptionSegments(ctx, after, resetProduct, reset.Start, segmentEnd); err != nil {
				return err
			}
			allowances, err = s.startSubscriptionAllowances(ctx, after, resetProduct, reset.Start, allowanceEnd)
			if err != nil {
				return err
			}
			segments, err = s.entitlements.SegmentsBySource(ctx, SourceSubscription, after.ID)
			if err != nil {
				return err
			}
		}
		allowances, err = s.updateSubscriptionAllowances(ctx, allowances, after, product, accessEnd, now, collector)
		if err != nil {
			return err
		}
	case restore:
		if err := s.insertSubscriptionSegments(ctx, after, product, now, accessEnd); err != nil {
			return err
		}
		allowances, err = s.resumeSubscriptionAllowances(ctx, allowances, after, now, collector)
		if err != nil {
			return err
		}
	default:
		for _, segment := range latestSubscriptionSegments(segments) {
			if segment.ProductID != after.ProductID || equalTime(segment.EndsAt, &accessEnd) {
				continue
			}
			if after.Status == SubscriptionRevoked {
				if segment.EndsAt == nil || segment.EndsAt.After(accessEnd) {
					collector.segment("segment_ended", segment, &accessEnd)
					if err := s.entitlements.EndSegment(ctx, segment.ID, accessEnd); err != nil {
						return err
					}
				}
			} else if err := s.entitlements.EndSegment(ctx, segment.ID, accessEnd); err != nil {
				return err
			}
		}
		allowances, err = s.updateSubscriptionAllowances(ctx, allowances, after, product, accessEnd, now, collector)
		if err != nil {
			return err
		}
	}
	current := latestAllowances(allowances)
	if err := s.projectSubscriptionBuckets(ctx, current, after, accessEnd, now, collector); err != nil {
		return err
	}
	if event != nil && event.Kind == "REFUND_REVERSED" {
		if err := s.restoreRefundedBuckets(ctx, after, event, accessEnd, collector); err != nil {
			return err
		}
	}
	causeID := after.ID
	causeType := "subscription"
	if after.Status == SubscriptionRevoked || event != nil && event.Kind == "REFUND_REVERSED" {
		if order, err := s.orders.OrderByChannelTxn(ctx, after.Channel, after.CurrentTransactionID); err == nil {
			if refund, err := s.refunds.RefundByKey(ctx, order.ID, "channel:"+after.CurrentTransactionID); err == nil {
				causeID, causeType = refund.ID, "refund"
			}
		}
	}
	if err := s.writeReclaimLog(ctx, after.source(), causeType, causeID, collector); err != nil {
		return err
	}
	keys := entitlementKeys(product)
	if before.ID != "" && before.ProductID != after.ProductID {
		old, err := s.catalog.GetProduct(ctx, before.ProductID)
		if err != nil {
			return err
		}
		keys = sortKeys(append(keys, entitlementKeys(old)...))
	}
	return s.refreshEntitlements(ctx, after.UserID, keys, subscriptionEventReason(before, after))
}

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

func (s *Service) insertSubscriptionSegments(ctx context.Context, sub *Subscription, product *Product, start, end time.Time) error {
	if !end.After(start) {
		return nil
	}
	for _, grant := range product.Grants {
		var typ, name string
		level := 1
		switch grant.Type {
		case GrantTier:
			typ, name, level = EntitlementTier, grant.Group, grant.Level
		case GrantFeature:
			typ, name = EntitlementFeature, grant.Key
		default:
			continue
		}
		if err := s.insertSegment(ctx, sub.source(), product, "", typ, name, level, start, &end); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) startSubscriptionAllowances(ctx context.Context, sub *Subscription, product *Product, start, end time.Time) ([]*Allowance, error) {
	for _, grant := range product.Grants {
		if grant.Type != GrantQuota || grant.Per == "" {
			continue
		}
		if err := s.startAllowance(ctx, sub.source(), grant, start, end, s.now()); err != nil {
			return nil, err
		}
	}
	return s.quota.AllowancesBySource(ctx, SourceSubscription, sub.ID)
}

func latestSubscriptionSegments(segments []*Segment) []*Segment {
	latest := map[string]*Segment{}
	for _, segment := range segments {
		key := segment.Type + "\x00" + segment.Name
		if latest[key] == nil || segment.StartsAt.After(latest[key].StartsAt) ||
			segment.StartsAt.Equal(latest[key].StartsAt) && (segment.CreatedAt.After(latest[key].CreatedAt) ||
				segment.CreatedAt.Equal(latest[key].CreatedAt) && segment.ID > latest[key].ID) {
			latest[key] = segment
		}
	}
	out := make([]*Segment, 0, len(latest))
	for _, segment := range latest {
		out = append(out, segment)
	}
	return out
}

func latestAllowances(allowances []*Allowance) map[string]*Allowance {
	out := map[string]*Allowance{}
	for _, allowance := range allowances {
		if out[allowance.Key] == nil || allowance.EndsAt.After(out[allowance.Key].EndsAt) ||
			allowance.EndsAt.Equal(out[allowance.Key].EndsAt) && (allowance.CreatedAt.After(out[allowance.Key].CreatedAt) ||
				allowance.CreatedAt.Equal(out[allowance.Key].CreatedAt) && allowance.ID > out[allowance.Key].ID) {
			out[allowance.Key] = allowance
		}
	}
	return out
}

func (s *Service) updateSubscriptionAllowances(ctx context.Context, allowances []*Allowance, sub *Subscription, product *Product, accessEnd time.Time, now time.Time, collector *reclaimCollector) ([]*Allowance, error) {
	current := latestAllowances(allowances)
	for _, grant := range product.Grants {
		if grant.Type != GrantQuota || grant.Per == "" {
			continue
		}
		allowance := current[grant.Key]
		if allowance == nil {
			if err := s.startAllowance(ctx, sub.source(), grant, sub.CurrentPeriodStart, sub.CurrentPeriodEnd, now); err != nil {
				return nil, err
			}
			continue
		}
		allowance.Amount, allowance.Per = grant.Amount, grant.Per
		allowance.Suspended = sub.Status == SubscriptionOnHold || sub.Status == SubscriptionRevoked
		if sub.Status == SubscriptionRevoked {
			if allowance.EndsAt.After(accessEnd) {
				collector.allowance("allowance_ended", allowance, accessEnd)
				allowance.EndsAt = accessEnd
			}
		} else {
			allowance.EndsAt = sub.CurrentPeriodEnd
		}
		if err := s.quota.SaveAllowance(ctx, allowance); err != nil {
			return nil, err
		}
		if sub.Status == SubscriptionActive || sub.Status == SubscriptionGrace {
			if err := s.issueAllowance(ctx, allowance.ID); err != nil {
				return nil, err
			}
		}
	}
	return s.quota.AllowancesBySource(ctx, SourceSubscription, sub.ID)
}

func (s *Service) resumeSubscriptionAllowances(ctx context.Context, allowances []*Allowance, sub *Subscription, now time.Time, collector *reclaimCollector) ([]*Allowance, error) {
	for _, allowance := range latestAllowances(allowances) {
		per, err := ParsePeriod(allowance.Per)
		if err != nil {
			return nil, err
		}
		allowance.EndsAt, allowance.Suspended = sub.CurrentPeriodEnd, false
		for !allowance.NextAt.After(now) && allowance.NextAt.Before(allowance.EndsAt) {
			allowance.Issued++
			allowance.NextAt = per.AddTo(allowance.AnchorAt, allowance.Issued, s.cfg.Location)
		}
		collector.add(ReclaimItem{Kind: "allowance_restored", ID: allowance.ID, Name: allowance.Key, EndsAt: &allowance.EndsAt})
		if err := s.quota.SaveAllowance(ctx, allowance); err != nil {
			return nil, err
		}
	}
	return s.quota.AllowancesBySource(ctx, SourceSubscription, sub.ID)
}

type subscriptionReset struct {
	Start             time.Time
	PreviousEnd       time.Time
	ProductID         string
	PreviousProductID string
}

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
	final := subscriptionReset{Start: after.CurrentPeriodStart, PreviousEnd: after.CurrentPeriodStart, ProductID: after.ProductID, PreviousProductID: before.ProductID}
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
			resets = append(resets, subscriptionReset{Start: *order.PeriodStart, PreviousEnd: previousEnd, ProductID: order.ProductID, PreviousProductID: previous.ProductID})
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

func (s *Service) closeSubscriptionInterval(ctx context.Context, segments []*Segment, allowances []*Allowance, previousProduct *Product, at time.Time, catchUp bool, collector *reclaimCollector) error {
	for _, segment := range segments {
		if !segment.StartsAt.Before(at) {
			collector.segment("segment_deleted", segment, nil)
			if err := s.entitlements.DeleteSegment(ctx, segment.ID); err != nil {
				return err
			}
		} else if segment.EndsAt == nil || segment.EndsAt.After(at) {
			collector.segment("segment_ended", segment, &at)
			if err := s.entitlements.EndSegment(ctx, segment.ID, at); err != nil {
				return err
			}
		}
	}
	periodKeys := map[string]bool{}
	for _, grant := range previousProduct.Grants {
		if grant.Type == GrantQuota && grant.Per != "" {
			periodKeys[grant.Key] = true
		}
	}
	for _, allowance := range latestAllowances(allowances) {
		if !periodKeys[allowance.Key] {
			continue
		}
		collector.allowance("allowance_ended", allowance, at)
		allowance.EndsAt, allowance.Suspended = at, !catchUp
		if err := s.quota.SaveAllowance(ctx, allowance); err != nil {
			return err
		}
		if catchUp {
			if err := s.issueAllowance(ctx, allowance.ID); err != nil {
				return err
			}
			updated, err := s.quota.LockAllowance(ctx, allowance.ID)
			if err != nil {
				return err
			}
			updated.Suspended = !updated.due(s.now())
			if err := s.quota.SaveAllowance(ctx, updated); err != nil {
				return err
			}
		}
	}
	return s.truncateSubscriptionBuckets(ctx, allowances, at, collector)
}

func (s *Service) subscriptionBuckets(ctx context.Context, allowances map[string]*Allowance) ([]*Bucket, error) {
	ids := make([]string, 0, len(allowances))
	locked := map[string]bool{}
	for _, allowance := range allowances {
		ids = append(ids, allowance.ID)
		key := allowance.UserID + "\x00" + allowance.Key
		if !locked[key] {
			if err := s.quota.LockAccount(ctx, allowance.UserID, allowance.Key); err != nil {
				return nil, err
			}
			locked[key] = true
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return s.quota.BucketsBySources(ctx, SourceAllowance, ids)
}

func (s *Service) truncateSubscriptionBuckets(ctx context.Context, allowances []*Allowance, at time.Time, collector *reclaimCollector) error {
	buckets, err := s.subscriptionBuckets(ctx, latestAllowances(allowances))
	if err != nil {
		return err
	}
	for _, bucket := range buckets {
		if bucket.ExpiresAt != nil && bucket.ExpiresAt.After(at) {
			before := *bucket.ExpiresAt
			bucket.ExpiresAt = &at
			collector.add(ReclaimItem{Kind: "bucket_reduced", ID: bucket.ID, Name: bucket.Key, PreviousEndsAt: &before, EndsAt: &at})
			if err := s.quota.SaveSubscriptionBucket(ctx, bucket); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) projectSubscriptionBuckets(ctx context.Context, allowances map[string]*Allowance, sub *Subscription, accessEnd time.Time, now time.Time, collector *reclaimCollector) error {
	buckets, err := s.subscriptionBuckets(ctx, allowances)
	if err != nil {
		return err
	}
	refundID := ""
	if sub.Status == SubscriptionRevoked {
		if order, err := s.orders.OrderByChannelTxn(ctx, sub.Channel, sub.CurrentTransactionID); err == nil {
			if refund, err := s.refunds.RefundByKey(ctx, order.ID, "channel:"+sub.CurrentTransactionID); err == nil {
				refundID = refund.ID
			}
		}
	}
	for _, bucket := range buckets {
		allowance := allowances[bucket.Key]
		if allowance == nil {
			continue
		}
		changed := false
		switch sub.Status {
		case SubscriptionGrace:
			if sub.GraceUntil != nil && bucket.ExpiresAt != nil && bucket.ExpiresAt.Equal(sub.CurrentPeriodEnd) {
				bucket.ExpiresAt = sub.GraceUntil
				changed = true
			}
		case SubscriptionOnHold:
			if bucket.ExpiresAt != nil && bucket.ExpiresAt.After(sub.CurrentPeriodEnd) && bucket.FrozenAt == nil {
				at := sub.CurrentPeriodEnd
				bucket.FrozenAt = &at
				changed = true
			}
		case SubscriptionActive:
			if bucket.FrozenAt != nil {
				bucket.FrozenAt = nil
				changed = true
			}
			if bucket.PeriodStart != nil && bucket.ExpiresAt != nil && bucket.ExpiresAt.After(sub.CurrentPeriodEnd) {
				end, err := subscriptionBucketPeriodEnd(allowance, bucket, s.cfg.Location)
				if err != nil {
					return err
				}
				bucket.ExpiresAt = &end
				changed = true
			}
		case SubscriptionRevoked:
			if bucket.RevokedAt == nil && bucket.ExpiresAt != nil && bucket.ExpiresAt.After(now) {
				bucket.RevokedAt, bucket.RefundID = &now, refundID
				collector.bucket("bucket_revoked", bucket, bucket.Remaining)
				changed = true
			}
		}
		if changed {
			if err := s.quota.SaveSubscriptionBucket(ctx, bucket); err != nil {
				return err
			}
		}
	}
	return nil
}

func subscriptionBucketPeriodEnd(allowance *Allowance, bucket *Bucket, loc *time.Location) (time.Time, error) {
	per, err := ParsePeriod(allowance.Per)
	if err != nil {
		return time.Time{}, err
	}
	for i := 0; i <= allowance.Issued; i++ {
		start := per.AddTo(allowance.AnchorAt, i, loc)
		if start.Equal(*bucket.PeriodStart) {
			return per.AddTo(allowance.AnchorAt, i+1, loc), nil
		}
	}
	return *bucket.ExpiresAt, nil
}

func (s *Service) restoreRefundedBuckets(ctx context.Context, sub *Subscription, event *StoreEvent, accessEnd time.Time, collector *reclaimCollector) error {

	if event.Transaction.TransactionID != sub.CurrentTransactionID {
		return nil
	}
	order, err := s.orders.OrderByChannelTxn(ctx, event.Transaction.Channel, event.Transaction.TransactionID)
	if errors.Is(err, ErrOrderNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	refund, err := s.refunds.RefundByKey(ctx, order.ID, "channel:"+event.Transaction.TransactionID)

	if err != nil || refund.Status != RefundReversed || refund.ChannelRefundID == "" || !accessEnd.After(s.now()) {
		return nil
	}
	buckets, err := s.quota.BucketsByRefund(ctx, refund.ID)
	if err != nil {
		return err
	}

	now := s.now()
	for _, bucket := range buckets {
		if bucket.RevokedAt == nil || bucket.ExpiresAt == nil || !bucket.ExpiresAt.After(now) {
			continue
		}
		bucket.RevokedAt, bucket.RefundID, bucket.FrozenAt = nil, "", nil
		collector.add(ReclaimItem{Kind: "bucket_restored", ID: bucket.ID, Name: bucket.Key, Remaining: bucket.Remaining})
		if err := s.quota.SaveSubscriptionBucket(ctx, bucket); err != nil {
			return err
		}
	}
	return nil
}
