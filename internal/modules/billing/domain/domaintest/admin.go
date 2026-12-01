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

func resultPage[T any](items []T, p page.Request) page.Result[T] {
	total, capped := len(items), len(items) > page.MaxTotal
	if capped {
		total = page.MaxTotal
	}
	start := min(p.Offset(), len(items))
	end := min(start+p.Size(), len(items))
	return page.Result[T]{Items: items[start:end], Total: total, TotalCapped: capped}
}

func inRange(at time.Time, from, to *time.Time) bool {
	return (from == nil || !at.Before(*from)) && (to == nil || at.Before(*to))
}

func (f *Store) ListOrders(_ context.Context, filter domain.OrderFilter, sort page.Sort, p page.Request) (page.Result[*domain.Order], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := []*domain.Order{}
	for _, o := range f.orders {
		if filter.UserID != "" && o.UserID != filter.UserID || filter.OrderID != "" && o.ID != filter.OrderID ||
			filter.ChannelTxnID != "" && o.ChannelTxnID != filter.ChannelTxnID || filter.ProductID != "" && o.ProductID != filter.ProductID ||
			len(filter.Status) > 0 && !slices.Contains(filter.Status, o.Status) || len(filter.Kind) > 0 && !slices.Contains(filter.Kind, o.Kind) ||
			len(filter.Channel) > 0 && !slices.Contains(filter.Channel, o.Channel) || !inRange(o.CreatedAt, filter.CreatedAtFrom, filter.CreatedAtTo) {
			continue
		}
		items = append(items, clone(o))
	}
	slices.SortFunc(items, func(a, b *domain.Order) int {
		var c int
		if sort.Field == "amount_cents" {
			c = cmp.Compare(a.AmountCents, b.AmountCents)
		} else {
			c = a.CreatedAt.Compare(b.CreatedAt)
		}
		if c == 0 {
			c = strings.Compare(a.ID, b.ID)
		}
		if sort.Desc {
			return -c
		}
		return c
	})
	return resultPage(items, p), nil
}

func (f *Store) DependentsByOrder(_ context.Context, upgradedID string) ([]domain.OrderUpgrade, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.OrderUpgrade
	for _, u := range f.upgrades {
		if u.UpgradedID == upgradedID {
			out = append(out, u)
		}
	}
	slices.SortFunc(out, func(a, b domain.OrderUpgrade) int {
		return cmp.Or(strings.Compare(a.CardID, b.CardID), strings.Compare(a.OrderID, b.OrderID))
	})
	return out, nil
}

func (f *Store) ListRefunds(_ context.Context, filter domain.RefundFilter, sort page.Sort, p page.Request) (page.Result[*domain.Refund], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := []*domain.Refund{}
	for _, r := range f.refunds {
		if filter.UserID != "" && r.UserID != filter.UserID || filter.OrderID != "" && r.OrderID != filter.OrderID ||
			len(filter.Status) > 0 && !slices.Contains(filter.Status, r.Status) || len(filter.Channel) > 0 && !slices.Contains(filter.Channel, r.Channel) ||
			!inRange(r.CreatedAt, filter.CreatedAtFrom, filter.CreatedAtTo) {
			continue
		}
		items = append(items, clone(r))
	}
	slices.SortFunc(items, func(a, b *domain.Refund) int {
		c := a.CreatedAt.Compare(b.CreatedAt)
		if sort.Field == "amount_cents" {
			c = cmp.Compare(a.AmountCents, b.AmountCents)
		}
		if c == 0 {
			c = strings.Compare(a.ID, b.ID)
		}
		if sort.Desc {
			return -c
		}
		return c
	})
	return resultPage(items, p), nil
}

func (f *Store) PageIssues(_ context.Context, filter domain.IssueFilter, p page.Request) (page.Result[*domain.Issue], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := []*domain.Issue{}
	for _, v := range f.issues {
		if len(filter.Kind) > 0 && !slices.Contains(filter.Kind, v.Kind) || len(filter.Status) > 0 && !slices.Contains(filter.Status, v.Status) {
			continue
		}
		items = append(items, clone(v))
	}
	slices.SortFunc(items, func(a, b *domain.Issue) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(b.ID, a.ID))
	})
	return resultPage(items, p), nil
}

func (f *Store) IssuesByOrder(_ context.Context, orderID string) ([]*domain.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := []*domain.Issue{}
	for _, v := range f.issues {
		if v.OrderID == orderID {
			items = append(items, clone(v))
		}
	}
	slices.SortFunc(items, func(a, b *domain.Issue) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	return items, nil
}

func (f *Store) GetNotification(_ context.Context, id string) (*domain.ChannelNotification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.notifications[id]
	if !ok {
		return nil, domain.ErrChannelNotificationNotFound
	}
	return clone(v), nil
}

func (f *Store) ListNotifications(_ context.Context, filter domain.NotificationFilter, p page.Request) (page.Result[*domain.ChannelNotification], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := []*domain.ChannelNotification{}
	for _, v := range f.notifications {
		if len(filter.Channel) > 0 && !slices.Contains(filter.Channel, v.Channel) || len(filter.Status) > 0 && !slices.Contains(filter.Status, v.Status) ||
			filter.OrderNumber != "" && v.Notification.OrderNumber != filter.OrderNumber || filter.Stuck && !v.ReceivedAt.Before(filter.StuckBefore) {
			continue
		}
		items = append(items, clone(v))
	}
	slices.SortFunc(items, func(a, b *domain.ChannelNotification) int {
		return cmp.Or(b.ReceivedAt.Compare(a.ReceivedAt), strings.Compare(b.ID, a.ID))
	})
	return resultPage(items, p), nil
}

func (f *Store) NotificationsByOrder(_ context.Context, orderNumber string) ([]*domain.ChannelNotification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := []*domain.ChannelNotification{}
	for _, v := range f.notifications {
		if v.Notification.OrderNumber == orderNumber {
			items = append(items, clone(v))
		}
	}
	slices.SortFunc(items, func(a, b *domain.ChannelNotification) int {
		return cmp.Or(a.ReceivedAt.Compare(b.ReceivedAt), strings.Compare(a.ID, b.ID))
	})
	return items, nil
}

func (f *Store) RequeueNotification(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.notifications[id]
	if !ok {
		return domain.ErrChannelNotificationNotFound
	}
	if v.Status != domain.NotificationFailed {
		return domain.ErrNotificationNotRetryable
	}
	v.Status, v.Error, v.ProcessedAt = domain.NotificationPending, "", nil
	return nil
}

func (f *Store) ReadAllowancesBySource(ctx context.Context, sourceType domain.SourceType, sourceID string) ([]*domain.Allowance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.Allowance
	for _, id := range slices.Sorted(maps.Keys(f.allowances)) {
		a := f.allowances[id]
		if a.SourceType == sourceType && a.SourceID == sourceID {
			out = append(out, clone(a))
		}
	}
	return out, nil
}

func (f *Store) ReadBucketsBySources(_ context.Context, sourceType domain.SourceType, sourceIDs []string) ([]*domain.Bucket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.Bucket{}
	for _, id := range slices.Sorted(maps.Keys(f.buckets)) {
		b := f.buckets[id]
		if b.SourceType == sourceType && slices.Contains(sourceIDs, b.SourceID) {
			out = append(out, clone(b))
		}
	}
	return out, nil
}

func (f *Store) CreateReclaimLog(_ context.Context, v *domain.ReclaimLog) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	v.CreatedAt = f.now()
	f.reclaims = append(f.reclaims, clone(v))
	return nil
}

func (f *Store) ReclaimLogsBySource(_ context.Context, sourceType domain.SourceType, sourceID string) ([]*domain.ReclaimLog, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.ReclaimLog
	for _, v := range f.reclaims {
		if v.SourceType == sourceType && v.SourceID == sourceID {
			out = append(out, clone(v))
		}
	}
	return out, nil
}

func (f *Store) ReclaimLogsByCause(_ context.Context, causeType, causeID string) ([]*domain.ReclaimLog, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.ReclaimLog
	for _, v := range f.reclaims {
		if v.CauseType == causeType && v.CauseID == causeID {
			out = append(out, clone(v))
		}
	}
	return out, nil
}

func (f *Store) ReclaimLogsByUser(_ context.Context, userID string) ([]*domain.ReclaimLog, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.ReclaimLog
	for _, v := range f.reclaims {
		if v.UserID == userID {
			out = append(out, clone(v))
		}
	}
	return out, nil
}
