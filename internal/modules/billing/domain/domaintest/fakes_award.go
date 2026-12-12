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

// ---- AwardRepository ----

func (f *Store) CreateAward(_ context.Context, v *domain.Award) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.awards {
		if v.Source == domain.AwardTrial && a.Source == domain.AwardTrial && a.UserID == v.UserID {
			return domain.ErrTrialUsed
		}
		if v.IdempotencyKey != "" && a.StaffID == v.StaffID && a.IdempotencyKey == v.IdempotencyKey {
			return domain.ErrAwardKeyTaken
		}
	}
	v.CreatedAt = f.now()
	f.awards[v.ID] = clone(v)
	return nil
}

func (f *Store) GetAward(_ context.Context, id string) (*domain.Award, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.awards[id]
	if !ok {
		return nil, domain.ErrAwardNotFound
	}
	return clone(v), nil
}

func (f *Store) LockAward(ctx context.Context, id string) (*domain.Award, error) {
	return f.GetAward(ctx, id)
}

func (f *Store) RevokeAward(_ context.Context, id string, at time.Time, staffID, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.awards[id]
	if !ok {
		return domain.ErrAwardNotFound
	}
	v.RevokedAt, v.RevokedBy, v.RevokeReason = &at, staffID, reason
	return nil
}

func (f *Store) PageAwardsByUser(_ context.Context, userID string, p page.Request) (page.Result[*domain.Award], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var all []*domain.Award
	for _, a := range f.awards {
		if a.UserID == userID {
			all = append(all, clone(a))
		}
	}
	slices.SortFunc(all, func(a, b *domain.Award) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(b.ID, a.ID))
	})
	return resultPage(all, p), nil
}

func (f *Store) AwardByKey(_ context.Context, staffID, key string) (*domain.Award, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.awards {
		if a.StaffID == staffID && a.IdempotencyKey == key {
			return clone(a), nil
		}
	}
	return nil, domain.ErrAwardNotFound
}

func (f *Store) TrialClaimed(_ context.Context, userID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.awards {
		if a.Source == domain.AwardTrial && a.UserID == userID {
			return true, nil
		}
	}
	return false, nil
}

func (f *Store) TrialClaims(context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for _, a := range f.awards {
		if a.Source == domain.AwardTrial {
			n++
		}
	}
	return n, nil
}
