//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing"
	"app.local/internal/modules/billing/domain"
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

func TestRepositories_AdminReadsDoNotLock(t *testing.T) {
	pool := pgtest.Pool(t, billing.Migrations)
	s := domaintest.StoresFrom(postgres.Deps(dbtx.NewHandle(pool)))
	ctx := t.Context()
	user, source := uuid.NewV7().String(), uuid.NewV7().String()
	o := &domain.Order{ID: source, UserID: user, ProductID: uuid.NewV7().String(), ListingID: uuid.NewV7().String(), ProductCode: "p",
		Channel: "wechatpay", Quantity: 1, ListAmountCents: 100, AmountCents: 100, Currency: "CNY", Status: domain.OrderPending,
		Origin: domain.OrderOriginClient, Ownership: domain.OwnershipPurchased, AmountKnown: true,
		IdempotencyKey: "admin-read", ExpiresAt: time.Now().Add(time.Hour)}
	if err := s.Orders.Create(ctx, o); err != nil {
		t.Fatal(err)
	}
	segment := &domain.Segment{ID: uuid.NewV7().String(), ProductID: o.ProductID, UserID: user, Type: domain.EntitlementTier, Name: "plan", Level: 1,
		SourceType: domain.SourceOrder, SourceID: source, StartsAt: time.Now()}
	if err := s.Entitlements.InsertSegment(ctx, segment); err != nil {
		t.Fatal(err)
	}
	allowance := &domain.Allowance{ID: uuid.NewV7().String(), UserID: user, Key: "credits", Amount: 100, Per: "P1M",
		SourceType: domain.SourceOrder, SourceID: source, AnchorAt: time.Now(), NextAt: time.Now(), EndsAt: time.Now().AddDate(0, 1, 0)}
	if err := s.Quota.CreateAllowance(ctx, allowance); err != nil {
		t.Fatal(err)
	}
	bucket := &domain.Bucket{ID: uuid.NewV7().String(), UserID: user, Key: "credits", Kind: domain.BucketAddon,
		SourceType: domain.SourceOrder, SourceID: source, Granted: 100, Remaining: 100, StartsAt: time.Now()}
	if _, err := s.Quota.InsertBucket(ctx, bucket); err != nil {
		t.Fatal(err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	for _, lock := range []struct{ query, id string }{
		{`SELECT id FROM orders WHERE id = $1 FOR UPDATE`, o.ID},
		{`SELECT id FROM entitlement_segments WHERE id = $1 FOR UPDATE`, segment.ID},
		{`SELECT id FROM quota_allowances WHERE id = $1 FOR UPDATE`, allowance.ID},
		{`SELECT id FROM quota_buckets WHERE id = $1 FOR UPDATE`, bucket.ID},
	} {
		if _, err := tx.Exec(ctx, lock.query, lock.id); err != nil {
			t.Fatal(err)
		}
	}
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	p, _ := page.New(1, 20)
	if _, err := s.Orders.ListOrders(readCtx, domain.OrderFilter{OrderID: o.ID}, page.Sort{Field: "created_at"}, p); err != nil {
		t.Fatalf("持锁时后台订单读取：%v", err)
	}
	if _, err := s.Entitlements.UserSegments(readCtx, user); err != nil {
		t.Fatalf("持锁时后台时段读取：%v", err)
	}
	if _, err := s.Quota.ReadAllowancesBySource(readCtx, domain.SourceOrder, source); err != nil {
		t.Fatalf("持锁时后台计划读取：%v", err)
	}
	if _, err := s.Quota.ReadBucketsBySources(readCtx, domain.SourceOrder, []string{source}); err != nil {
		t.Fatalf("持锁时后台桶读取：%v", err)
	}
}
