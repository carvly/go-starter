package domaintest

import (
	"cmp"
	"context"
	"slices"

	"app.local/internal/modules/billing/domain"
)

// ---- TrialRepository ----

func cloneTrial(v *domain.Trial) *domain.Trial {
	c := clone(v)
	c.Conditions = cloneConditions(v.Conditions)
	return c
}

// trialGroupTaken 报告启用 v 会不会和同一档位组另一份启用的试用冲突（uk_trials_tier_group）。
func (f *Store) trialGroupTaken(v *domain.Trial) bool {
	if v.Status != domain.TrialActive {
		return false
	}
	for _, t := range f.trials {
		if t.ID != v.ID && t.Status == domain.TrialActive && t.TierGroup == v.TierGroup {
			return true
		}
	}
	return false
}

func (f *Store) CreateTrial(_ context.Context, v *domain.Trial) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.trialGroupTaken(v) {
		return domain.ErrTrialGroupTaken
	}
	now := f.now()
	v.CreatedAt, v.UpdatedAt = now, now
	f.trials[v.ID] = cloneTrial(v)
	return nil
}

func (f *Store) UpdateTrial(_ context.Context, v *domain.Trial) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, ok := f.trials[v.ID]
	if !ok {
		return domain.ErrTrialNotFound
	}
	if cur.Version != v.Version {
		return domain.ErrTrialConflict
	}
	if f.trialGroupTaken(v) {
		return domain.ErrTrialGroupTaken
	}
	v.Version++
	v.CreatedAt, v.UpdatedAt = cur.CreatedAt, f.now()
	f.trials[v.ID] = cloneTrial(v)
	return nil
}

func (f *Store) GetTrial(_ context.Context, id string) (*domain.Trial, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.trials[id]
	if !ok {
		return nil, domain.ErrTrialNotFound
	}
	return cloneTrial(v), nil
}

func (f *Store) trialList(keep func(*domain.Trial) bool, order func(a, b *domain.Trial) int) []*domain.Trial {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.Trial{}
	for _, t := range f.trials {
		if keep(t) {
			out = append(out, cloneTrial(t))
		}
	}
	slices.SortFunc(out, order)
	return out
}

func (f *Store) AllTrials(context.Context) ([]*domain.Trial, error) {
	return f.trialList(func(*domain.Trial) bool { return true }, func(a, b *domain.Trial) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	}), nil
}

func (f *Store) ActiveTrials(context.Context) ([]*domain.Trial, error) {
	return f.trialList(func(t *domain.Trial) bool { return t.Status == domain.TrialActive }, func(a, b *domain.Trial) int {
		return cmp.Compare(a.TierGroup, b.TierGroup)
	}), nil
}

// LockActiveTrial 在内存实现里不加锁：领取与修改的并发语义由 Postgres 上的集成测试验证。
func (f *Store) LockActiveTrial(_ context.Context, tierGroup string) (*domain.Trial, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.trials {
		if t.Status == domain.TrialActive && t.TierGroup == tierGroup {
			return cloneTrial(t), nil
		}
	}
	return nil, domain.ErrTrialNotFound
}
