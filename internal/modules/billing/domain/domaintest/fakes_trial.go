package domaintest

import (
	"context"

	"app.local/internal/modules/billing/domain"
)

// ---- TrialRepository ----

func cloneTrial(v *domain.Trial) *domain.Trial {
	c := clone(v)
	c.Conditions = cloneConditions(v.Conditions)
	return c
}

func (f *Store) GetTrial(context.Context) (*domain.Trial, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.trial == nil {
		return &domain.Trial{}, nil
	}
	return cloneTrial(f.trial), nil
}

func (f *Store) SaveTrial(_ context.Context, v *domain.Trial) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur := int64(0)
	if f.trial != nil {
		cur = f.trial.Version
	}
	if f.trial != nil && cur != v.Version {
		return domain.ErrTrialConflict
	}
	v.Version = cur + 1
	v.UpdatedAt = f.now()
	f.trial = cloneTrial(v)
	return nil
}

// LockTrial 在内存实现里不加锁：领取与修改的并发语义由 Postgres 上的集成测试验证。
func (f *Store) LockTrial(ctx context.Context) (*domain.Trial, error) {
	return f.GetTrial(ctx)
}
