//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"uuid"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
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
	p.Code, p.Kind, p.Duration = "pro_subscription", domain.ProductSubscription, ""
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
	return domain.Config{Location: loc, OrderTTL: 30 * time.Minute, RedeemPlatforms: []string{"web"}, Currency: "CNY"}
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

// subscriptionSegments 是订阅的时段，按开始时间排序。
func (e *pgEnv) subscriptionSegments(t *testing.T, user string) [][2]time.Time {
	t.Helper()
	rows, err := e.h.Resolve(t.Context()).Query(t.Context(), `SELECT starts_at, ends_at FROM membership_segments
		WHERE user_id = $1 AND source_type = 'subscription' ORDER BY starts_at`, user)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out [][2]time.Time
	for rows.Next() {
		var s [2]time.Time
		if err := rows.Scan(&s[0], &s[1]); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// award 员工给用户发一段会员。
func (e *pgEnv) award(t *testing.T, user string, level int, duration string) *domain.Award {
	t.Helper()
	a, err := e.svc.GrantAward(t.Context(), domain.AwardInput{UserID: user, Level: level, Duration: duration, Source: domain.AwardAdmin,
		StaffID: uuid.NewV7().String(), Reason: "测试", IdempotencyKey: uuid.NewV7().String()})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// 订阅续费与到期快照的重排并发：锁顺序都是 LockUser → LockState，不死锁；排在订阅后面的卡跟着续费后移，卡不与覆盖现在的
// 订阅重叠，结果与串行一致。
func TestService_ConcurrentSubscriptionRenewalAndSweep(t *testing.T) {
	e := newPGSubscriptionEnv(t)
	e.listing(t, e.product.ID, "pro.monthly")
	user := uuid.NewV7().String()
	now := time.Now().Truncate(time.Microsecond)
	first := storeTransaction("txn-1", "pro.monthly", now.Add(-time.Hour), now.Add(time.Hour))
	if err := e.apply(t, user, storeSnapshot(first, domain.SubscriptionActive)); err != nil {
		t.Fatal(err)
	}
	e.award(t, user, 2, "P7D")
	renewal := storeTransaction("txn-2", "pro.monthly", now.Add(time.Hour), now.Add(time.Hour).AddDate(0, 1, 0))
	renewal.SignedDate = now
	noErrors(t, parallel(4, func(i int) error {
		if i == 0 {
			return e.apply(t, user, storeSnapshot(renewal, domain.SubscriptionActive))
		}
		_, err := e.svc.RefreshDueMemberships(t.Context())
		return err
	}))
	cards := e.cardSegments(t, user)
	subEnd := now.Add(time.Hour).AddDate(0, 1, 0)
	if len(cards) != 1 || !cards[0][0].Equal(subEnd) {
		t.Fatalf("排在订阅后面的卡跟着续费后移到 %s：%v", subEnd, cards)
	}
	if subs := e.subscriptionSegments(t, user); len(subs) == 0 || !subs[len(subs)-1][1].Equal(subEnd) {
		t.Fatalf("订阅的访问延到 %s：%v", subEnd, subs)
	}
	if level, err := e.svc.Level(t.Context(), user); err != nil || level != 2 {
		t.Fatalf("级别：%d %v", level, err)
	}
}

// 订阅组内升级与到期快照的重排并发：升级立即生效，不死锁。
func TestService_ConcurrentSubscriptionUpgradeAndSweep(t *testing.T) {
	e := newPGSubscriptionEnv(t)
	e.listing(t, e.product.ID, "pro.monthly")
	upgraded := proCard()
	upgraded.Code, upgraded.Kind, upgraded.Level, upgraded.Duration = "ultimate_subscription", domain.ProductSubscription, 3, ""
	e.createProduct(t, &upgraded)
	e.listing(t, upgraded.ID, "ultimate.monthly")
	user := uuid.NewV7().String()
	now := time.Now().Truncate(time.Microsecond)
	first := storeTransaction("txn-1", "pro.monthly", now.AddDate(0, -1, 0), now)
	if err := e.apply(t, user, storeSnapshot(first, domain.SubscriptionActive)); err != nil {
		t.Fatal(err)
	}
	upgrade := storeTransaction("txn-2", "ultimate.monthly", now, now.AddDate(0, 1, 0))
	noErrors(t, parallel(3, func(i int) error {
		if i == 0 {
			return e.apply(t, user, storeSnapshot(upgrade, domain.SubscriptionActive))
		}
		_, err := e.svc.RefreshDueMemberships(t.Context())
		return err
	}))
	if level, err := e.svc.Level(t.Context(), user); err != nil || level != 3 {
		t.Fatalf("升级后的级别：%d %v", level, err)
	}
}

// 订阅撤销与会员卡入账并发：都先锁用户，不死锁；卡在撤销之前入账时订阅还覆盖现在，判断不通过、不发放；之后入账时发放、
// 立即生效。两种先后都得到一致的时间线。
func TestService_ConcurrentSubscriptionRevokeAndConfirm(t *testing.T) {
	e := newPGSubscriptionEnv(t)
	e.listing(t, e.product.ID, "pro.monthly")
	card := proCard()
	card.Code = "pro_card"
	e.createProduct(t, &card)
	l := &domain.Listing{ProductID: card.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive, AmountCents: 5800}
	d := postgres.Deps(e.h)
	d.Users, d.Publisher = domaintest.Users{DefaultLive: true}, e.pub
	d.Channels = domain.NewChannels([]domain.Channel{&pgStore{}, e.ch}, []string{"apple", "wechatpay"})
	d.Config = e.svcConfig(t)
	e.svc = domain.NewService(d)
	domaintest.Define(e.svc)
	if err := e.svc.CreateListing(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	user := uuid.NewV7().String()
	o := e.order(t, user, l, 1)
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
		return e.svc.ConfirmPayment(t.Context(), "wechatpay", o.ID, domain.PaymentResult{ChannelTxnID: "t-" + o.ID, AmountCents: o.AmountCents, Currency: o.Currency, PaidAt: time.Now()})
	}))
	level, err := e.svc.Level(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	delivered := e.terms(t, user) == 1
	if delivered && level != 2 || !delivered && (level != 0 || e.systemRefunds(t, o) != 1) {
		t.Fatalf("发放了 %v，级别 %d", delivered, level)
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
	level, err := e.svc.Level(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	subscriptions, _, err := e.svc.Subscriptions(t.Context(), user, "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if level != 0 || len(subscriptions) != 1 || subscriptions[0].DeletedAt == nil || subscriptions[0].Status != domain.SubscriptionExpired {
		t.Fatalf("注销后不能重建会员：level=%d subscriptions=%+v", level, subscriptions)
	}
}
