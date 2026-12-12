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
		"LockUser":         func() error { return s.Memberships.LockUser(ctx, id) },
		"LockState":        func() error { _, err := s.Memberships.LockState(ctx, id); return err },
		"LockTrial":        func() error { _, err := s.Trials.LockTrial(ctx); return err },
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
	term := &domain.Term{ID: uuid.NewV7().String(), UserID: user, Level: 1, SourceType: domain.SourceOrder, SourceID: source,
		GrantedAt: time.Now(), Duration: "P1M", Count: 1}
	if err := s.Memberships.CreateTerm(ctx, term); err != nil {
		t.Fatal(err)
	}
	segment := &domain.Segment{ID: uuid.NewV7().String(), UserID: user, Level: 1, SourceType: domain.SourceOrder, SourceID: source,
		TermID: term.ID, StartsAt: time.Now(), EndsAt: time.Now().AddDate(0, 1, 0)}
	if err := s.Memberships.InsertSegment(ctx, segment); err != nil {
		t.Fatal(err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	for _, lock := range []struct{ query, id string }{
		{`SELECT id FROM orders WHERE id = $1 FOR UPDATE`, o.ID},
		{`SELECT id FROM membership_terms WHERE id = $1 FOR UPDATE`, term.ID},
		{`SELECT id FROM membership_segments WHERE id = $1 FOR UPDATE`, segment.ID},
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
	if _, err := s.Memberships.Segments(readCtx, user); err != nil {
		t.Fatalf("持锁时后台时段读取：%v", err)
	}
	if _, err := s.Memberships.TermsByUser(readCtx, user); err != nil {
		t.Fatalf("持锁时后台时长读取：%v", err)
	}
	if _, err := s.Memberships.TermBySource(readCtx, domain.SourceOrder, source); err != nil {
		t.Fatalf("持锁时订单详情的时长读取：%v", err)
	}
}
