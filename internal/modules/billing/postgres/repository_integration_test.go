//go:build integration

package postgres_test

import (
	"errors"
	"testing"
	"time"
	"uuid"

	"app.local/internal/modules/billing"
	"app.local/internal/modules/billing/domain/domaintest"
	"app.local/internal/modules/billing/postgres"
	"app.local/internal/platform/dbtx"
	"app.local/internal/platform/postgres/pgtest"
)

func stores(t *testing.T) domaintest.Stores {
	return domaintest.StoresFrom(postgres.Deps(pgtest.Handle(t, billing.Migrations)))
}

func TestRepositories_Contract(t *testing.T) {
	domaintest.RunContract(t, stores)
}

// 带行锁或 advisory lock 的方法必须在事务里调用：在事务外，锁会随自动提交立刻释放，等于没锁，所以直接报错。
func TestRepositories_LocksRequireTransaction(t *testing.T) {
	s := stores(t)
	ctx := t.Context()
	id := uuid.NewV7().String()
	for name, call := range map[string]func() error{
		"Orders.Lock":      func() error { _, err := s.Orders.Lock(ctx, id); return err },
		"LockNotification": func() error { _, err := s.Notifications.LockNotification(ctx, id); return err },
		"LockState":        func() error { _, err := s.Entitlements.LockState(ctx, id, "tier", "plan"); return err },
		"LockAccount":      func() error { return s.Quota.LockAccount(ctx, id, "credits") },
		"LockAllowance":    func() error { _, err := s.Quota.LockAllowance(ctx, id); return err },
		"UsableBuckets":    func() error { _, err := s.Quota.UsableBuckets(ctx, id, "credits", time.Now()); return err },
		"OpenDebts":        func() error { _, err := s.Quota.OpenDebts(ctx, id, "credits"); return err },
	} {
		if err := call(); !errors.Is(err, dbtx.ErrNoTransaction) {
			t.Errorf("%s 在事务外调用：%v", name, err)
		}
	}
}
