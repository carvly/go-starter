package domaintest

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
)

func (f *Store) UserSegments(_ context.Context, userID string) ([]*domain.Segment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.Segment
	for _, v := range f.segments {
		if v.UserID == userID {
			out = append(out, clone(v))
		}
	}
	slices.SortFunc(out, func(a, b *domain.Segment) int {
		return cmp.Or(a.StartsAt.Compare(b.StartsAt), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (f *Store) GetAllowance(_ context.Context, id string) (*domain.Allowance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.allowances[id]
	if !ok {
		return nil, domain.ErrAllowanceNotFound
	}
	return clone(v), nil
}

func (f *Store) AllowancesByUser(_ context.Context, userID string) ([]*domain.Allowance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.Allowance
	for _, v := range f.allowances {
		if v.UserID == userID {
			out = append(out, clone(v))
		}
	}
	slices.SortFunc(out, func(a, b *domain.Allowance) int {
		return cmp.Or(a.AnchorAt.Compare(b.AnchorAt), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (f *Store) GetBucket(_ context.Context, id string) (*domain.Bucket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.buckets[id]
	if !ok {
		return nil, domain.ErrBucketNotFound
	}
	return clone(v), nil
}

func (f *Store) RevokeBucketByStaff(_ context.Context, id string, at time.Time, staffID, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.buckets[id]
	if !ok {
		return domain.ErrBucketNotFound
	}
	v.RevokedAt, v.RevokedBy, v.RevokeReason = &at, staffID, reason
	return nil
}

func (f *Store) UserBuckets(_ context.Context, userID string, remainingOnly bool, p page.Request) (page.Result[*domain.Bucket], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.Bucket{}
	for _, v := range f.buckets {
		if v.UserID == userID && (!remainingOnly || v.Remaining > 0 && v.RevokedAt == nil) {
			out = append(out, clone(v))
		}
	}
	slices.SortFunc(out, func(a, b *domain.Bucket) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(b.ID, a.ID))
	})
	return resultPage(out, p), nil
}

func (f *Store) DebtsByUser(_ context.Context, userID string) ([]*domain.Debt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.Debt
	for _, v := range f.debts {
		if v.UserID == userID && v.Remaining > 0 {
			out = append(out, clone(v))
		}
	}
	slices.SortFunc(out, func(a, b *domain.Debt) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.UsageID, b.UsageID))
	})
	return out, nil
}
