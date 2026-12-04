//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"uuid"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
	"app.local/internal/modules/billing/events"
	"app.local/internal/modules/billing/postgres"
)

type pgStore struct{}

func (*pgStore) Name() string                 { return "apple" }
func (*pgStore) Title() string                { return "Apple" }
func (*pgStore) ManageURL() string            { return "https://apps.apple.com/account/subscriptions" }
func (*pgStore) ProductKey(ref string) string { return "productId=" + ref }
func (*pgStore) PreparePurchase(string, string) (*domain.Invocation, error) {
	return nil, nil
}
func (*pgStore) VerifyTransaction(string) (domain.StoreTransaction, error) {
	return domain.StoreTransaction{}, nil
}
func (*pgStore) Status(context.Context, string, string) (domain.StoreSnapshot, error) {
	return domain.StoreSnapshot{}, nil
}
func (*pgStore) History(context.Context, string, string, string) (domain.StoreHistoryPage, error) {
	return domain.StoreHistoryPage{}, nil
}

type pgSubscriptionEnv struct {
	*pgEnv
	product *domain.Product
}

func newPGSubscriptionEnv(t *testing.T) *pgSubscriptionEnv {
	e := &pgSubscriptionEnv{pgEnv: newPGService(t)}
	d := postgres.Deps(e.h)
	d.Users, d.Publisher = domaintest.Users{DefaultLive: true}, e.pub
	d.Channels = domain.NewChannels([]domain.Channel{&pgStore{}}, []string{"apple"})
	d.Config = e.svcConfig(t)
	e.svc = domain.NewService(d)
	domaintest.Define(e.svc)
	p := proCard()
	p.Code, p.Kind = "plan_pro_subscription", domain.ProductSubscription
	p.Status = domain.ProductActive
	if err := e.svc.CreateProduct(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	e.product = &p
	return e
}

func (e *pgEnv) svcConfig(t *testing.T) domain.Config {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	return domain.Config{Location: loc, OrderTTL: 30 * time.Minute, RedeemPlatforms: []string{"web"}}
}

func (e *pgSubscriptionEnv) createProduct(t *testing.T, p *domain.Product) {
	t.Helper()
	p.Status = domain.ProductActive
	if err := e.svc.CreateProduct(t.Context(), p); err != nil {
		t.Fatal(err)
	}
}

func (e *pgSubscriptionEnv) listing(t *testing.T, productID, ref string) {
	t.Helper()
	l := &domain.Listing{ProductID: productID, Channel: "apple", ChannelApp: "com.example.app",
		ExternalRef: map[string]string{"productId": ref}, PriceSource: domain.PriceChannel, Status: domain.ListingActive}
	if err := e.svc.CreateListing(t.Context(), l); err != nil {
		t.Fatal(err)
	}
}

func storeSnapshot(tx domain.StoreTransaction, status domain.SubscriptionStatus) domain.StoreSnapshot {
	return domain.StoreSnapshot{ChannelApp: tx.ChannelApp, ChannelGroup: tx.ChannelGroup, Ref: tx.OriginalTransactionID,
		ProductRef: tx.ProductRef, Transaction: tx, Renewal: domain.StoreRenewal{AutoRenew: true, AutoRenewProductRef: tx.ProductRef},
		Status: status, ObservedAt: tx.SignedDate}
}

func storeTransaction(id, ref string, start, end time.Time) domain.StoreTransaction {
	return domain.StoreTransaction{Channel: "apple", ChannelApp: "com.example.app", ChannelGroup: "group", ProductRef: ref,
		TransactionID: id, OriginalTransactionID: "original-1", AmountCents: 5800, Currency: "CNY", AmountKnown: true,
		Ownership: domain.OwnershipPurchased, PurchaseDate: start, ExpiresDate: &end, SignedDate: start}
}

func (e *pgSubscriptionEnv) apply(t *testing.T, user string, snapshot domain.StoreSnapshot) error {
	t.Helper()
	return e.svc.ApplyStoreState(t.Context(), domain.ApplyStoreStateInput{OwnerID: user, Current: &snapshot})
}

func TestService_ConcurrentSubscriptionRenewalAndAllowance(t *testing.T) {
	e := newPGSubscriptionEnv(t)
	e.listing(t, e.product.ID, "pro.monthly")
	user := uuid.NewV7().String()
	now := time.Now().Truncate(time.Microsecond)
	first := storeTransaction("txn-1", "pro.monthly", now.AddDate(0, -1, 0), now)
	if err := e.apply(t, user, storeSnapshot(first, domain.SubscriptionActive)); err != nil {
		t.Fatal(err)
	}
	renewal := storeTransaction("txn-2", "pro.monthly", now, now.AddDate(0, 1, 0))
	noErrors(t, parallel(2, func(i int) error {
		if i == 0 {
			return e.apply(t, user, storeSnapshot(renewal, domain.SubscriptionActive))
		}
		_, err := e.svc.IssueDueAllowances(t.Context())
		return err
	}))
	var buckets, granted int
	if err := e.h.Resolve(t.Context()).QueryRow(t.Context(), `SELECT count(*), coalesce(sum(granted), 0) FROM quota_buckets`).Scan(&buckets, &granted); err != nil {
		t.Fatal(err)
	}
	if buckets != 2 || granted != 6000 {
		t.Fatalf("续费与定时发放只发两个周期：buckets=%d granted=%d", buckets, granted)
	}
}

func TestService_ConcurrentSubscriptionUpgradeAndAllowance(t *testing.T) {
	e := newPGSubscriptionEnv(t)
	e.listing(t, e.product.ID, "pro.monthly")
	upgraded := proCard()
	upgraded.Code, upgraded.Kind = "plan_ultimate_subscription", domain.ProductSubscription
	upgraded.Grants[0].Level = 3
	upgraded.Grants[1].Amount = 5000
	e.createProduct(t, &upgraded)
	e.listing(t, upgraded.ID, "ultimate.monthly")
	user := uuid.NewV7().String()
	now := time.Now().Truncate(time.Microsecond)
	first := storeTransaction("txn-1", "pro.monthly", now.AddDate(0, -1, 0), now)
	if err := e.apply(t, user, storeSnapshot(first, domain.SubscriptionActive)); err != nil {
		t.Fatal(err)
	}
	upgrade := storeTransaction("txn-2", "ultimate.monthly", now, now.AddDate(0, 1, 0))
	noErrors(t, parallel(2, func(i int) error {
		if i == 0 {
			return e.apply(t, user, storeSnapshot(upgrade, domain.SubscriptionActive))
		}
		_, err := e.svc.IssueDueAllowances(t.Context())
		return err
	}))
	level, err := e.svc.TierLevel(t.Context(), user, "plan")
	if err != nil {
		t.Fatal(err)
	}
	balances, err := e.svc.Balances(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	if level != 3 || len(balances) != 1 || balances[0].Total != 5000 || balances[0].Debt != 0 {
		t.Fatalf("升级后的权益与额度一致：level=%d balances=%+v", level, balances)
	}
}

func TestService_ConcurrentSubscriptionRevokeAndUsage(t *testing.T) {
	e := newPGSubscriptionEnv(t)
	e.listing(t, e.product.ID, "pro.monthly")
	setupMeter(t, e.pgEnv)
	user := uuid.NewV7().String()
	now := time.Now().Truncate(time.Microsecond)
	first := storeTransaction("txn-1", "pro.monthly", now, now.AddDate(0, 1, 0))
	if err := e.apply(t, user, storeSnapshot(first, domain.SubscriptionActive)); err != nil {
		t.Fatal(err)
	}
	revoked := first
	revoked.SignedDate = now.Add(time.Minute)
	revoked.RevocationDate = &now
	noErrors(t, parallel(2, func(i int) error {
		if i == 0 {
			return e.apply(t, user, storeSnapshot(revoked, domain.SubscriptionRevoked))
		}
		return e.svc.RecordUsage(t.Context(), events.UsageRecorded{UsageID: uuid.NewV7().String(), UserID: user, Meter: "chat_tokens", Quantity: 100, OccurredAt: now})
	}))
	balances, err := e.svc.Balances(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	var used int64
	if err := e.h.Resolve(t.Context()).QueryRow(t.Context(), `SELECT coalesce(sum(amount), 0) FROM quota_allocations`).Scan(&used); err != nil {
		t.Fatal(err)
	}
	var total, debt int64
	if len(balances) == 1 {
		total, debt = balances[0].Total, balances[0].Debt
	}
	if len(balances) > 1 || total != 0 || used+debt != 100 {
		t.Fatalf("撤销与用量守恒：balances=%+v used=%d", balances, used)
	}
}

func TestService_ConcurrentSubscriptionDeletionAndApply(t *testing.T) {
	e := newPGSubscriptionEnv(t)
	e.listing(t, e.product.ID, "pro.monthly")
	user := uuid.NewV7().String()
	now := time.Now().Truncate(time.Microsecond)
	first := storeTransaction("txn-1", "pro.monthly", now, now.AddDate(0, 1, 0))
	if err := e.apply(t, user, storeSnapshot(first, domain.SubscriptionActive)); err != nil {
		t.Fatal(err)
	}
	renewal := storeTransaction("txn-2", "pro.monthly", now.AddDate(0, 1, 0), now.AddDate(0, 2, 0))
	noErrors(t, parallel(2, func(i int) error {
		if i == 0 {
			return e.svc.DeleteUserData(t.Context(), user)
		}
		return e.apply(t, user, storeSnapshot(renewal, domain.SubscriptionActive))
	}))
	level, err := e.svc.TierLevel(t.Context(), user, "plan")
	if err != nil {
		t.Fatal(err)
	}
	balances, err := e.svc.Balances(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	subscriptions, _, err := e.svc.Subscriptions(t.Context(), user, "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if level != 0 || len(balances) != 0 || len(subscriptions) != 1 || subscriptions[0].DeletedAt == nil || subscriptions[0].Status != domain.SubscriptionExpired {
		t.Fatalf("注销后不能重建权益：level=%d balances=%+v subscriptions=%+v", level, balances, subscriptions)
	}
}
