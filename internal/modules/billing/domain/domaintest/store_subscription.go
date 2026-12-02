package domaintest

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
)

func (f *Store) ListingByExternalRef(_ context.Context, channel, channelApp, externalKey string) (*domain.Listing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range f.listings {
		if l.Channel == channel && l.ChannelApp == channelApp && l.ExternalKey() == externalKey {
			return cloneListing(l), nil
		}
	}
	return nil, domain.ErrListingNotFound
}

func (f *Store) OrderByChannelTxn(_ context.Context, channel, txnID string) (*domain.Order, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, o := range f.orders {
		if o.Channel == channel && o.ChannelTxnID == txnID {
			return cloneOrder(o), nil
		}
	}
	return nil, domain.ErrOrderNotFound
}

func (f *Store) LockByChannelTxn(ctx context.Context, channel, txnID string) (*domain.Order, error) {
	return f.OrderByChannelTxn(ctx, channel, txnID)
}

func (f *Store) SaveStoreOrder(_ context.Context, v *domain.Order) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orders[v.ID]
	if !ok {
		return domain.ErrOrderNotFound
	}
	createdAt := o.CreatedAt
	if v.Origin == domain.OrderOriginChannel {
		createdAt = v.CreatedAt
	}
	*o = *cloneOrder(v)
	o.CreatedAt, o.UpdatedAt = createdAt, f.now()
	return nil
}

func (f *Store) OrdersBySubscription(_ context.Context, subscriptionID string) ([]*domain.Order, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.Order
	for _, o := range f.orders {
		if o.SubscriptionID == subscriptionID {
			out = append(out, cloneOrder(o))
		}
	}
	slices.SortFunc(out, func(a, b *domain.Order) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func cloneSubscription(v *domain.Subscription) *domain.Subscription {
	c := clone(v)
	for _, p := range []**time.Time{&c.GraceUntil, &c.ChannelRevokedAt, &c.NextSyncAt, &c.SyncedAt, &c.EndedAt, &c.DeletedAt} {
		if *p != nil {
			*p = clone(*p)
		}
	}
	return c
}

func (f *Store) CreateSubscription(_ context.Context, v *domain.Subscription) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.subscriptions {
		if s.Channel == v.Channel && s.ChannelApp == v.ChannelApp && s.ChannelRef == v.ChannelRef {
			return domain.ErrSubscriptionTaken
		}
	}
	now := f.now()
	v.CreatedAt, v.UpdatedAt = now, now
	f.subscriptions[v.ID] = cloneSubscription(v)
	return nil
}

func (f *Store) GetSubscription(_ context.Context, id string) (*domain.Subscription, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.subscriptions[id]
	if !ok {
		return nil, domain.ErrSubscriptionNotFound
	}
	return cloneSubscription(v), nil
}

func (f *Store) LockSubscription(ctx context.Context, id string) (*domain.Subscription, error) {
	return f.GetSubscription(ctx, id)
}

func (f *Store) SubscriptionByChannelRef(_ context.Context, channel, app, ref string) (*domain.Subscription, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, v := range f.subscriptions {
		if v.Channel == channel && v.ChannelApp == app && v.ChannelRef == ref {
			return cloneSubscription(v), nil
		}
	}
	return nil, domain.ErrSubscriptionNotFound
}

func (f *Store) LockSubscriptionByChannelRef(ctx context.Context, channel, app, ref string) (*domain.Subscription, error) {
	return f.SubscriptionByChannelRef(ctx, channel, app, ref)
}

func (f *Store) SaveSubscription(_ context.Context, v *domain.Subscription) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, ok := f.subscriptions[v.ID]
	if !ok {
		return domain.ErrSubscriptionNotFound
	}
	v.CreatedAt, v.UpdatedAt = cur.CreatedAt, f.now()
	f.subscriptions[v.ID] = cloneSubscription(v)
	return nil
}

func (f *Store) PageSubscriptionsByUser(_ context.Context, userID, cursor string, limit int) ([]*domain.Subscription, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var all []*domain.Subscription
	for _, v := range f.subscriptions {
		if v.UserID == userID {
			all = append(all, cloneSubscription(v))
		}
	}
	return pageDesc(all, func(v *domain.Subscription) (time.Time, string) { return v.CreatedAt, v.ID }, cursor, limit)
}

func (f *Store) SubscriptionsByUser(_ context.Context, userID string) ([]*domain.Subscription, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.Subscription
	for _, id := range slices.Sorted(maps.Keys(f.subscriptions)) {
		if v := f.subscriptions[id]; v.UserID == userID {
			out = append(out, cloneSubscription(v))
		}
	}
	return out, nil
}

func (f *Store) DueSubscriptions(_ context.Context, now time.Time, limit int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var due []*domain.Subscription
	for _, v := range f.subscriptions {
		if v.DeletedAt == nil && v.NextSyncAt != nil && !v.NextSyncAt.After(now) {
			due = append(due, v)
		}
	}
	slices.SortFunc(due, func(a, b *domain.Subscription) int {
		return cmp.Or(a.NextSyncAt.Compare(*b.NextSyncAt), strings.Compare(a.ID, b.ID))
	})
	out := []string{}
	for _, v := range due[:min(limit, len(due))] {
		out = append(out, v.ID)
	}
	return out, nil
}

func (f *Store) ListSubscriptions(_ context.Context, filter domain.SubscriptionFilter, p page.Request) (page.Result[*domain.Subscription], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var all []*domain.Subscription
	for _, v := range f.subscriptions {
		if filter.UserID != "" && v.UserID != filter.UserID || filter.Channel != "" && v.Channel != filter.Channel ||
			len(filter.Status) > 0 && !slices.Contains(filter.Status, v.Status) || filter.AutoRenew != nil && v.AutoRenew != *filter.AutoRenew ||
			filter.ExpiresAtFrom != nil && v.CurrentPeriodEnd.Before(*filter.ExpiresAtFrom) ||
			filter.ExpiresAtTo != nil && !v.CurrentPeriodEnd.Before(*filter.ExpiresAtTo) {
			continue
		}
		all = append(all, cloneSubscription(v))
	}
	slices.SortFunc(all, func(a, b *domain.Subscription) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(b.ID, a.ID))
	})
	start := min(p.Offset(), len(all))
	end := min(start+p.Size(), len(all))
	return page.Result[*domain.Subscription]{Items: all[start:end], Total: min(len(all), page.MaxTotal), TotalCapped: len(all) > page.MaxTotal}, nil
}

func (f *Store) LockClaimable(_ context.Context, channel, ref string) ([]*domain.ChannelNotification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.ChannelNotification
	for _, v := range f.notifications {
		if v.Channel == channel && v.Notification.OriginalTransactionID == ref && (v.Status == domain.NotificationUnclaimed || v.Status == domain.NotificationPending) {
			out = append(out, cloneNotification(v))
		}
	}
	slices.SortFunc(out, func(a, b *domain.ChannelNotification) int {
		return cmp.Or(a.Notification.StoreEvent.ObservedAt.Compare(b.Notification.StoreEvent.ObservedAt),
			strings.Compare(a.Notification.NotificationID, b.Notification.NotificationID))
	})
	return out, nil
}

func (f *Store) NotificationsByOriginalTransaction(_ context.Context, channel, ref string) ([]*domain.ChannelNotification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.ChannelNotification
	for _, v := range f.notifications {
		if v.Channel == channel && v.Notification.OriginalTransactionID == ref {
			out = append(out, cloneNotification(v))
		}
	}
	slices.SortFunc(out, func(a, b *domain.ChannelNotification) int {
		return cmp.Or(a.ReceivedAt.Compare(b.ReceivedAt), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (f *Store) IssuesByUser(_ context.Context, userID string) ([]*domain.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.Issue
	for _, id := range slices.Sorted(maps.Keys(f.issues)) {
		if issue := f.issues[id]; issue.UserID == userID {
			out = append(out, clone(issue))
		}
	}
	return out, nil
}

func (f *Store) ReverseRefund(_ context.Context, v *domain.Refund) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.refunds[v.ID]
	if !ok {
		return false, domain.ErrRefundNotFound
	}
	if r.Status != domain.RefundSucceeded {
		return false, nil
	}
	r.Status, r.ReversedAt, r.ObservedAt, r.UpdatedAt = domain.RefundReversed, v.ReversedAt, v.ObservedAt, f.now()
	return true, nil
}

func (f *Store) SaveSubscriptionBucket(_ context.Context, v *domain.Bucket) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.buckets[v.ID]
	if !ok {
		return domain.ErrBucketNotFound
	}
	b.ExpiresAt, b.FrozenAt, b.RevokedAt, b.RefundID = v.ExpiresAt, v.FrozenAt, v.RevokedAt, v.RefundID
	return nil
}

func (f *Store) BucketsByRefund(_ context.Context, refundID string) ([]*domain.Bucket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.Bucket
	for _, id := range slices.Sorted(maps.Keys(f.buckets)) {
		if b := f.buckets[id]; b.RefundID == refundID {
			out = append(out, clone(b))
		}
	}
	return out, nil
}

func (f *Store) RecordRevocation(_ context.Context, v *domain.StoreRevocation) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, current := range f.revocations {
		if current.Channel == v.Channel && current.TransactionID == v.TransactionID {
			if !current.ObservedAt.Before(v.ObservedAt) {
				return false, nil
			}
			current.ObservedAt, current.RevokedAt, current.UpdatedAt = v.ObservedAt, v.RevokedAt, f.now()
			return true, nil
		}
	}
	now := f.now()
	v.CreatedAt, v.UpdatedAt = now, now
	f.revocations[v.ID] = clone(v)
	return true, nil
}

func (f *Store) RevocationsBySubscription(_ context.Context, subscriptionID string) ([]*domain.StoreRevocation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	orderIDs := map[string]bool{}
	for _, order := range f.orders {
		if order.SubscriptionID == subscriptionID {
			orderIDs[order.ID] = true
		}
	}
	var out []*domain.StoreRevocation
	for _, revocation := range f.revocations {
		if orderIDs[revocation.OrderID] {
			out = append(out, clone(revocation))
		}
	}
	slices.SortFunc(out, func(a, b *domain.StoreRevocation) int {
		return cmp.Or(a.ObservedAt.Compare(b.ObservedAt), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}
