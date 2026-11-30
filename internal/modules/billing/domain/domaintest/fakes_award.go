package domaintest

import (
	"context"
	"slices"
	"time"

	"app.local/internal/modules/billing/domain"
)

// ---- AwardRepository ----

func (f *Store) CreateAward(_ context.Context, v *domain.Award) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v.Source == domain.AwardTrial {
		for _, a := range f.awards {
			if a.Source == domain.AwardTrial && a.UserID == v.UserID && a.TierGroup == v.TierGroup {
				return domain.ErrTrialUsed
			}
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

func (f *Store) TrialGroups(_ context.Context, userID string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for _, a := range f.awards {
		if a.Source == domain.AwardTrial && a.UserID == userID {
			out = append(out, a.TierGroup)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (f *Store) PageAwardsByUser(_ context.Context, userID, cursor string, limit int) ([]*domain.Award, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var all []*domain.Award
	for _, a := range f.awards {
		if a.UserID == userID {
			all = append(all, clone(a))
		}
	}
	return pageDesc(all, func(a *domain.Award) (time.Time, string) { return a.CreatedAt, a.ID }, cursor, limit)
}
