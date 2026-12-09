package domain_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
)

type fakeStore struct {
	tx           domain.StoreTransaction
	status       domain.StoreSnapshot
	history      domain.StoreHistoryPage
	statusErr    error
	historyErr   error
	notification domain.Notification
	statusCalls  int
	historyCalls int
}

func (*fakeStore) Name() string                 { return "apple" }
func (*fakeStore) Title() string                { return "Apple" }
func (*fakeStore) ManageURL() string            { return "https://apps.apple.com/account/subscriptions" }
func (*fakeStore) ProductKey(ref string) string { return "productId=" + ref }
func (*fakeStore) PreparePurchase(orderID, productRef string) (*domain.Invocation, error) {
	return &domain.Invocation{Payload: map[string]any{"app_account_token": orderID, "product_id": productRef}}, nil
}
func (f *fakeStore) VerifyTransaction(string) (domain.StoreTransaction, error) { return f.tx, nil }
func (f *fakeStore) Status(context.Context, string, string) (domain.StoreSnapshot, error) {
	f.statusCalls++
	return f.status, f.statusErr
}
func (f *fakeStore) History(context.Context, string, string, string) (domain.StoreHistoryPage, error) {
	f.historyCalls++
	return f.history, f.historyErr
}

func (f *fakeStore) ParseNotification(context.Context, domain.RawNotification) (*domain.Notification, error) {
	n := f.notification
	return &n, nil
}
func (*fakeStore) Reply(_ domain.RawNotification, _ *domain.Notification, ok bool) domain.NotificationAck {
	if ok {
		return domain.NotificationAck{Status: http.StatusOK}
	}
	return domain.NotificationAck{Status: http.StatusInternalServerError}
}

type subscriptionEnv struct {
	*env
	store      *fakeStore
	subProduct *domain.Product
	listing    *domain.Listing
}

func newSubscriptionEnv(t *testing.T) *subscriptionEnv {
	e := &subscriptionEnv{env: newEnv(t), store: &fakeStore{}}
	e.users.DefaultLive = true
	e.withChannels(domain.NewChannels([]domain.Channel{e.store}, []string{"apple"}))
	p := proMonthCard()
	p.Code, p.Kind = "plan_pro_subscription", domain.ProductSubscription
	e.subProduct = e.product(p)
	e.listing = &domain.Listing{ProductID: e.subProduct.ID, Channel: "apple", ChannelApp: "com.example.app",
		ExternalRef: map[string]string{"productId": "pro.monthly"}, PriceSource: domain.PriceChannel, Status: domain.ListingActive}
	if err := e.svc.CreateListing(t.Context(), e.listing); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *subscriptionEnv) transaction(id string, start, end time.Time) domain.StoreTransaction {
	return domain.StoreTransaction{Channel: "apple", ChannelApp: "com.example.app", ChannelGroup: "apple-group",
		ProductRef: "pro.monthly", TransactionID: id, OriginalTransactionID: "original-1", AmountCents: 5800,
		Currency: "CNY", AmountKnown: true, Ownership: domain.OwnershipPurchased, PurchaseDate: start,
		ExpiresDate: &end, SignedDate: start}
}

func (e *subscriptionEnv) snapshot(tx domain.StoreTransaction, status domain.SubscriptionStatus) domain.StoreSnapshot {
	return domain.StoreSnapshot{ChannelApp: tx.ChannelApp, ChannelGroup: tx.ChannelGroup, Ref: tx.OriginalTransactionID,
		ProductRef: tx.ProductRef, Transaction: tx, Renewal: domain.StoreRenewal{AutoRenew: true, AutoRenewProductRef: tx.ProductRef, SignedDate: tx.SignedDate},
		Status: status, ObservedAt: tx.SignedDate}
}

func (e *subscriptionEnv) apply(user string, current domain.StoreSnapshot, history *domain.StoreHistoryPage, event *domain.StoreEvent) {
	e.t.Helper()
	if err := e.svc.ApplyStoreState(e.t.Context(), domain.ApplyStoreStateInput{OwnerID: user, Current: &current, History: history, Event: event}); err != nil {
		e.t.Fatalf("ApplyStoreState: %v", err)
	}
}

func (e *subscriptionEnv) subscription(user string) *domain.Subscription {
	e.t.Helper()
	items, _, err := e.svc.Subscriptions(e.t.Context(), user, "", 20)
	if err != nil || len(items) != 1 {
		e.t.Fatalf("Subscriptions = %+v, %v", items, err)
	}
	return items[0]
}

func (e *subscriptionEnv) orders(user string) []*domain.Order {
	e.t.Helper()
	items, _, err := e.svc.Orders(e.t.Context(), user, "", 100)
	if err != nil {
		e.t.Fatal(err)
	}
	return items
}

func TestSubscription_FirstPurchaseIsIdempotent(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	current := e.snapshot(tx, domain.SubscriptionActive)
	e.apply(user, current, nil, nil)
	e.apply(user, current, nil, nil)
	sub := e.subscription(user)
	if sub.Status != domain.SubscriptionActive || !sub.AutoRenew || sub.ChannelRef != "original-1" || e.tier(user, "plan") != 2 {
		t.Fatalf("首购：%+v", sub)
	}
	if got := e.planUntil(user); !got.Equal(tx.PurchaseDate.AddDate(0, 1, 0)) {
		t.Fatalf("权益截止：%s", got)
	}
	if got := e.balance(user, "credits").Total; got != 5000 {
		t.Fatalf("首月额度：%d", got)
	}
	orders := e.orders(user)
	if len(orders) != 1 || orders[0].Status != domain.OrderPaid || orders[0].Kind != domain.OrderKindPurchase || orders[0].ChannelTxnID != "txn-1" || orders[0].SubscriptionID != sub.ID ||
		!orders[0].ExpiresAt.Equal(tx.PurchaseDate) {
		t.Fatalf("订单幂等与支付截止：%+v", orders)
	}
}

func TestSubscription_AnnualPlanIssuesMonthly(t *testing.T) {
	e := newSubscriptionEnv(t)
	p := proMonthCard()
	p.Code, p.Kind, p.Period = "plan_pro_annual", domain.ProductSubscription, "P1Y"
	product := e.product(p)
	listing := &domain.Listing{ProductID: product.ID, Channel: "apple", ChannelApp: "com.example.app",
		ExternalRef: map[string]string{"productId": "pro.yearly"}, PriceSource: domain.PriceChannel, Status: domain.ListingActive}
	if err := e.svc.CreateListing(t.Context(), listing); err != nil {
		t.Fatal(err)
	}
	user := newUser()
	tx := e.transaction("annual-1", e.clock, e.clock.AddDate(1, 0, 0))
	tx.ProductRef = "pro.yearly"
	e.apply(user, e.snapshot(tx, domain.SubscriptionActive), nil, nil)
	if got := e.balance(user, "credits").Total; got != 5000 {
		t.Fatalf("年付首购只发首月：%d", got)
	}
	e.at(e.clock.AddDate(0, 1, 0))
	if _, err := e.svc.IssueDueAllowances(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := e.balance(user, "credits").Total; got != 5000 {
		t.Fatalf("第二个月只发一个桶，旧桶已到期：%d", got)
	}
	quota, err := e.svc.UserQuota(t.Context(), user)
	if err != nil || len(quota.Allowances) != 1 || quota.Allowances[0].Issued != 2 {
		t.Fatalf("年付计划：%+v, %v", quota, err)
	}
}

func TestSubscription_ContinuousRenewalKeepsAnchor(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	start := e.clock
	first := e.transaction("txn-1", start, start.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), nil, nil)
	e.at(first.PurchaseDate.AddDate(0, 1, 0))
	second := e.transaction("txn-2", e.clock, e.clock.AddDate(0, 1, 0))
	history := &domain.StoreHistoryPage{ExpectedRevision: "", Revision: "revision-1", Transactions: []domain.StoreTransaction{second}}
	e.apply(user, e.snapshot(second, domain.SubscriptionActive), history, nil)
	orders := e.orders(user)
	if len(orders) != 2 {
		t.Fatalf("续费订单：%+v", orders)
	}
	for _, o := range orders {
		if o.ChannelTxnID == "txn-2" && o.Kind != domain.OrderKindRenewal {
			t.Fatalf("同商品后续交易是 renewal：%+v", o)
		}
	}
	quota, err := e.svc.UserQuota(t.Context(), user)
	if err != nil || len(quota.Allowances) != 1 || !quota.Allowances[0].AnchorAt.Equal(start) || quota.Allowances[0].Issued != 2 {
		t.Fatalf("连续续费保留锚点：%+v, %v", quota, err)
	}
	if got := e.balance(user, "credits").Total; got != 5000 || e.subscription(user).HistoryRevision != "revision-1" {
		t.Fatalf("续费额度或游标：%d %+v", got, e.subscription(user))
	}
}

func TestSubscription_OldRefundDoesNotRevokeCurrentPeriod(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	start := e.clock
	first := e.transaction("txn-1", start, start.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), nil, nil)
	e.at(start.AddDate(0, 1, 0))
	second := e.transaction("txn-2", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(second, domain.SubscriptionActive), nil, nil)
	event := &domain.StoreEvent{Kind: "REFUND", Transaction: first, ObservedAt: e.clock.Add(time.Hour)}
	e.apply(user, e.snapshot(second, domain.SubscriptionActive), nil, event)
	if e.tier(user, "plan") != 2 || e.subscription(user).Status != domain.SubscriptionActive || e.balance(user, "credits").Total != 5000 {
		t.Fatal("旧交易退款不能收回新周期")
	}
	orders, _, err := e.svc.Orders(t.Context(), user, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range orders {
		if o.ChannelTxnID == "txn-1" && o.RefundedCents != 0 {
			t.Fatalf("未知退款金额不能写成 0 元已退：%+v", o)
		}
	}
}

func TestSubscription_RefundAndReverseRestoreOnlyRemaining(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	current := e.snapshot(tx, domain.SubscriptionActive)
	e.apply(user, current, nil, nil)
	e.advance(5 * day)
	refundTx := tx
	at := e.clock
	refundTx.RevocationDate = &at
	refund := &domain.StoreEvent{Kind: "REFUND", Transaction: refundTx, ObservedAt: at}
	e.apply(user, current, nil, refund)
	if e.tier(user, "plan") != 0 || e.balance(user, "credits").Total != 0 || e.subscription(user).Status != domain.SubscriptionRevoked {
		t.Fatal("当前交易退款收回当前权益")
	}
	e.advance(2 * day)
	reverse := &domain.StoreEvent{Kind: "REFUND_REVERSED", Transaction: tx, ObservedAt: e.clock}
	e.apply(user, current, nil, reverse)
	if e.tier(user, "plan") != 2 || e.balance(user, "credits").Total != 5000 || e.subscription(user).Status != domain.SubscriptionActive {
		t.Fatalf("反转恢复未过期剩余量：tier=%d quota=%d sub=%+v", e.tier(user, "plan"), e.balance(user, "credits").Total, e.subscription(user))
	}
	if got := e.planUntil(user); !got.Equal(*tx.ExpiresDate) {
		t.Fatalf("恢复到原访问截止，不补空档：%s", got)
	}
}

func TestSubscription_GraceDoesNotIssueAnotherPeriod(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	start := e.clock
	tx := e.transaction("txn-1", start, start.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(tx, domain.SubscriptionActive), nil, nil)
	e.at(start.AddDate(0, 1, 0).Add(-5 * day))
	graceUntil := start.AddDate(0, 1, 0).Add(10 * day)
	current := e.snapshot(tx, domain.SubscriptionGrace)
	current.ObservedAt = e.clock
	current.Renewal.SignedDate = e.clock
	current.Renewal.GraceUntil = &graceUntil
	e.apply(user, current, nil, nil)
	if got := e.planUntil(user); !got.Equal(graceUntil) || e.balance(user, "credits").Total != 5000 {
		t.Fatalf("宽限期只延当前权益和桶：%s %d", got, e.balance(user, "credits").Total)
	}
	e.at(start.AddDate(0, 1, 0).Add(day))
	if _, err := e.svc.IssueDueAllowances(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := e.balance(user, "credits").Total; got != 5000 {
		t.Fatalf("宽限期没有新桶：%d", got)
	}
}

func TestSubscription_StaleHistoryPageDoesNotApplyOrRewind(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	first := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	initial := &domain.StoreHistoryPage{ExpectedRevision: "", Revision: "revision-1", Transactions: []domain.StoreTransaction{first}}
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), initial, nil)
	second := e.transaction("txn-2", e.clock.AddDate(0, 1, 0), e.clock.AddDate(0, 2, 0))
	stale := &domain.StoreHistoryPage{ExpectedRevision: "old", Revision: "bad", Transactions: []domain.StoreTransaction{second}}
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), stale, nil)
	if len(e.orders(user)) != 1 || e.subscription(user).HistoryRevision != "revision-1" || len(e.pub.SubscriptionSyncs) == 0 {
		t.Fatalf("旧 History 页必须丢弃并重排队：orders=%d sub=%+v", len(e.orders(user)), e.subscription(user))
	}
}

func TestSubscription_ProductChangeStartsNewPlan(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	first := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), nil, nil)
	max := proMonthCard()
	max.Code, max.Kind, max.Title = "plan_max_subscription", domain.ProductSubscription, "Max 订阅"
	for i := range max.Grants {
		if max.Grants[i].Type == domain.GrantTier {
			max.Grants[i].Level = 3
		}
		if max.Grants[i].Type == domain.GrantQuota {
			max.Grants[i].Amount = 10000
		}
	}
	maxProduct := e.product(max)
	maxListing := &domain.Listing{ProductID: maxProduct.ID, Channel: "apple", ChannelApp: "com.example.app",
		ExternalRef: map[string]string{"productId": "max.monthly"}, PriceSource: domain.PriceChannel, Status: domain.ListingActive}
	if err := e.svc.CreateListing(t.Context(), maxListing); err != nil {
		t.Fatal(err)
	}
	e.advance(10 * day)
	second := e.transaction("txn-2", e.clock, e.clock.AddDate(0, 1, 0))
	second.ProductRef = "max.monthly"
	e.apply(user, e.snapshot(second, domain.SubscriptionActive), nil, nil)
	if e.tier(user, "plan") != 3 || e.balance(user, "credits").Total != 10000 {
		t.Fatalf("立即换档位截旧周期并发新周期：tier=%d quota=%d", e.tier(user, "plan"), e.balance(user, "credits").Total)
	}
	quota, err := e.svc.UserQuota(t.Context(), user)
	if err != nil || len(quota.Allowances) != 2 {
		t.Fatalf("旧计划结束、新计划开始：%+v, %v", quota, err)
	}
	for _, allowance := range quota.Allowances {
		if allowance.Amount == 5000 && !allowance.Suspended || allowance.Amount == 10000 && allowance.Issued != 1 {
			t.Fatalf("档位变化计划：%+v", allowance)
		}
	}
}

func TestSubscription_MultipleHistoryPagesProjectOnlyAtEnd(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	start := e.clock
	first := e.transaction("txn-1", start, start.AddDate(0, 1, 0))
	initial := &domain.StoreHistoryPage{ExpectedRevision: "", Revision: "revision-1", HasMore: true, Transactions: []domain.StoreTransaction{first}}
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), initial, nil)
	second := e.transaction("txn-2", start.AddDate(0, 1, 0), start.AddDate(0, 2, 0))
	third := e.transaction("txn-3", start.AddDate(0, 2, 0), start.AddDate(0, 3, 0))
	e.at(start.AddDate(0, 2, 0))
	page1 := &domain.StoreHistoryPage{ExpectedRevision: "revision-1", Revision: "revision-2", HasMore: true, Transactions: []domain.StoreTransaction{second}}
	e.apply(user, e.snapshot(third, domain.SubscriptionActive), page1, nil)
	if len(e.orders(user)) != 3 || e.subscription(user).HistoryRevision != "revision-2" {
		t.Fatalf("中间页补齐具体订单但不提前投影：%+v", e.orders(user))
	}
	page2 := &domain.StoreHistoryPage{ExpectedRevision: "revision-2", Revision: "revision-3", Transactions: []domain.StoreTransaction{third}}
	e.apply(user, e.snapshot(third, domain.SubscriptionActive), page2, nil)
	if len(e.orders(user)) != 3 || e.balance(user, "credits").Total != 5000 {
		t.Fatalf("最后一页补齐订单和已到期额度：orders=%d quota=%d", len(e.orders(user)), e.balance(user, "credits").Total)
	}
	quota, err := e.svc.UserQuota(t.Context(), user)
	if err != nil || len(quota.Allowances) != 1 || quota.Allowances[0].Issued != 3 || !quota.Allowances[0].AnchorAt.Equal(start) {
		t.Fatalf("连续多页保留锚点并逐周期补齐：%+v, %v", quota, err)
	}
}

func TestSubscription_ReverseFirstConvergesWithLateRefund(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	current := e.snapshot(tx, domain.SubscriptionActive)
	e.apply(user, current, nil, nil)
	e.advance(day)
	reverse := &domain.StoreEvent{Kind: "REFUND_REVERSED", Transaction: tx, ObservedAt: e.clock}
	e.apply(user, current, nil, reverse)
	late := &domain.StoreEvent{Kind: "REFUND", Transaction: tx, ObservedAt: e.clock.Add(-time.Hour)}
	e.apply(user, current, nil, late)
	if e.tier(user, "plan") != 2 || e.balance(user, "credits").Total != 5000 || e.subscription(user).Status != domain.SubscriptionActive {
		t.Fatal("reverse-first 与 refund-first 必须收敛到相同权益")
	}
}

func TestSubscription_OwnershipCannotMove(t *testing.T) {
	e := newSubscriptionEnv(t)
	firstUser, secondUser := newUser(), newUser()
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	current := e.snapshot(tx, domain.SubscriptionActive)
	e.apply(firstUser, current, nil, nil)
	err := e.svc.ApplyStoreState(t.Context(), domain.ApplyStoreStateInput{OwnerID: secondUser, Current: &current})
	wantIs(t, err, domain.ErrPurchaseOwnedByOther)
	if e.tier(firstUser, "plan") != 2 || e.tier(secondUser, "plan") != 0 {
		t.Fatal("交易归属不能转移")
	}
}

func TestSubscription_UnmappedCurrentDoesNotDropFinancialEvents(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	first := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), nil, nil)
	e.advance(day)
	unknown := e.transaction("txn-unknown", e.clock, e.clock.AddDate(0, 1, 0))
	unknown.ProductRef = "not.configured"
	refund := &domain.StoreEvent{Kind: "REFUND", Transaction: first, ObservedAt: e.clock}
	e.apply(user, e.snapshot(unknown, domain.SubscriptionActive), nil, refund)
	if got := len(e.orders(user)); got != 1 {
		t.Fatalf("未映射商品不伪造订单，也不阻断其它事实：%d", got)
	}
	if kinds := e.issueKinds(); !slices.Contains(kinds, domain.IssueStoreProductUnmapped) {
		t.Fatalf("未映射商品必须有待处理：%v", kinds)
	}
}

func TestSubscription_ClientPurchaseBindsPreparedOrder(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	o, err := e.svc.CreateOrder(t.Context(), user, domain.CreateOrderInput{ListingID: e.listing.ID, Quantity: 1,
		IdempotencyKey: newUser(), Client: domain.ClientContext{Platform: "ios", Version: "1.0.0", Channels: []string{"apple"}}})
	if err != nil {
		t.Fatal(err)
	}
	if o.ClientPayload["app_account_token"] != o.ID || o.ClientPayload["product_id"] != "pro.monthly" || o.AmountKnown {
		t.Fatalf("StoreKit 调起参数：%+v", o)
	}
	tx := e.transaction("txn-client", e.clock, e.clock.AddDate(0, 1, 0))
	tx.AppAccountToken = o.ID
	e.store.tx = tx
	e.store.status = e.snapshot(tx, domain.SubscriptionActive)
	e.store.history = domain.StoreHistoryPage{Revision: "revision-1", Transactions: []domain.StoreTransaction{tx}}
	gotOrder, sub, err := e.svc.SubmitPurchase(t.Context(), user, "apple", "signed-jws")
	if err != nil {
		t.Fatal(err)
	}
	if gotOrder.ID != o.ID || gotOrder.Status != domain.OrderPaid || gotOrder.ChannelTxnID != tx.TransactionID || sub.UserID != user {
		t.Fatalf("提交购买回填预建订单：order=%+v sub=%+v", gotOrder, sub)
	}
	if e.tier(user, "plan") != 2 || len(e.orders(user)) != 1 {
		t.Fatal("客户端提交必须完成验签、权威查询和入账后才返回")
	}
}

func TestSubscription_UnclaimedNotificationIsAppliedOnSubmit(t *testing.T) {
	e := newSubscriptionEnv(t)
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	event := &domain.StoreEvent{Kind: "SUBSCRIBED", Transaction: tx, ObservedAt: e.clock, NotificationID: "notification-1"}
	e.store.notification = domain.Notification{NotificationID: "notification-1", Type: "SUBSCRIBED", TransactionID: tx.TransactionID,
		OriginalTransactionID: tx.OriginalTransactionID, StoreEvent: event}
	if _, err := e.svc.ReceiveNotification(t.Context(), "apple", domain.RawNotification{}); err != nil {
		t.Fatal(err)
	}
	id := e.pub.ChannelNotifications[0]
	if err := e.svc.HandleChannelNotification(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if got := e.env.store.ChannelNotifications()[0].Status; got != domain.NotificationUnclaimed {
		t.Fatalf("无 owner 的通知进入 unclaimed：%s", got)
	}
	user := newUser()
	e.store.tx, e.store.status = tx, e.snapshot(tx, domain.SubscriptionActive)
	e.store.history = domain.StoreHistoryPage{Transactions: []domain.StoreTransaction{tx}}
	if _, _, err := e.svc.SubmitPurchase(t.Context(), user, "apple", "signed-jws"); err != nil {
		t.Fatal(err)
	}
	if got := e.env.store.ChannelNotifications()[0].Status; got != domain.NotificationDone {
		t.Fatalf("认领后事件实际应用才 done：%s", got)
	}
}

func TestSubscription_DeleteLeavesTombstoneAndNeverRestoresEntitlements(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	first := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), nil, nil)
	if err := e.svc.DeleteUserData(t.Context(), user); err != nil {
		t.Fatal(err)
	}
	sub := e.subscription(user)
	if sub.DeletedAt == nil || sub.Status != domain.SubscriptionExpired || sub.AutoRenew || sub.NextSyncAt != nil || e.tier(user, "plan") != 0 {
		t.Fatalf("注销 tombstone：%+v", sub)
	}
	e.advance(10 * day)
	second := e.transaction("txn-2", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(second, domain.SubscriptionActive), nil, nil)
	if len(e.orders(user)) != 2 || e.tier(user, "plan") != 0 || e.balance(user, "credits").Total != 0 {
		t.Fatal("注销后的迟到交易只补财务事实，不能重建权益")
	}
	sub = e.subscription(user)
	if sub.DeletedAt == nil || sub.Status != domain.SubscriptionExpired || sub.AutoRenew {
		t.Fatalf("迟到快照不能清除 tombstone：%+v", sub)
	}
}

func TestSubscription_DeletionGuardRechecksChannel(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(tx, domain.SubscriptionActive), nil, nil)
	e.store.status = e.snapshot(tx, domain.SubscriptionActive)
	code, err := e.svc.SubscriptionDeletionBlocker(t.Context(), user)
	if err != nil || code != "billing_active_subscription" {
		t.Fatalf("自动续费阻塞注销：%q %v", code, err)
	}
	e.store.statusErr = errors.New("Apple unavailable")
	code, err = e.svc.SubscriptionDeletionBlocker(t.Context(), user)
	if err != nil || code != "billing_subscription_status_unknown" {
		t.Fatalf("状态不可确认 fail closed：%q %v", code, err)
	}
}

func TestSubscription_ConsumptionRequestIsOnlyRecorded(t *testing.T) {
	e := newSubscriptionEnv(t)
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.store.notification = domain.Notification{NotificationID: "consumption-1", Type: "CONSUMPTION_REQUEST", TransactionID: tx.TransactionID,
		OriginalTransactionID: tx.OriginalTransactionID, StoreEvent: &domain.StoreEvent{Kind: "CONSUMPTION_REQUEST", Transaction: tx, ObservedAt: e.clock}}
	if _, err := e.svc.ReceiveNotification(t.Context(), "apple", domain.RawNotification{}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.HandleChannelNotification(t.Context(), e.pub.ChannelNotifications[0]); err != nil {
		t.Fatal(err)
	}
	if got := e.env.store.ChannelNotifications()[0].Status; got != domain.NotificationDone {
		t.Fatalf("消耗信息请求只留痕：%s", got)
	}
	if e.store.statusCalls != 0 || e.store.historyCalls != 0 {
		t.Fatalf("消耗信息请求不应查询 Apple：status=%d history=%d", e.store.statusCalls, e.store.historyCalls)
	}
}

func TestSubscription_SyncFailureWaitsForTwentyFourHours(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(tx, domain.SubscriptionActive), nil, nil)
	sub := e.subscription(user)
	e.store.statusErr = errors.New("Apple unavailable")
	e.advance(23 * time.Hour)
	if err := e.svc.SyncSubscription(t.Context(), sub.ID); err == nil {
		t.Fatal("同步错误应交给队列重试")
	}
	if got := e.issueKinds(); len(got) != 0 {
		t.Fatalf("首次临时错误不应制造待处理：%v", got)
	}
	e.advance(time.Hour)
	if err := e.svc.SyncSubscription(t.Context(), sub.ID); err == nil {
		t.Fatal("同步错误应交给队列重试")
	}
	if got := e.issueKinds(); !slices.Equal(got, []domain.IssueKind{domain.IssueSubscriptionSyncFailed}) {
		t.Fatalf("距上次成功满 24 小时才记待处理：%v", got)
	}
}

func TestSubscription_CatalogIncludesCurrentSubscription(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(tx, domain.SubscriptionActive), nil, nil)
	catalog, err := e.svc.Catalog(t.Context(), user, domain.ClientContext{Platform: "ios", Channels: []string{"apple"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Groups) != 1 || len(catalog.Groups[0].Tiers) != 1 {
		t.Fatalf("订阅商品目录：%+v", catalog.Groups)
	}
	item := catalog.Groups[0].Tiers[0]
	if item.Subscription == nil || item.Subscription.ChannelRef != tx.OriginalTransactionID || item.Subscription.ProductCode != e.subProduct.Code {
		t.Fatalf("商品应带当前订阅摘要：%+v", item.Subscription)
	}
	for _, listing := range item.Listings {
		if item.Promotions[listing.ID] != nil {
			t.Fatal("Apple 选项不应返回优惠价")
		}
	}
}

func (e *subscriptionEnv) receiveStoreEvent(id, kind string, tx domain.StoreTransaction, observed time.Time) string {
	e.t.Helper()
	e.store.notification = domain.Notification{NotificationID: id, Type: kind, TransactionID: tx.TransactionID,
		OriginalTransactionID: tx.OriginalTransactionID, StoreEvent: &domain.StoreEvent{Kind: kind, Transaction: tx, ObservedAt: observed, NotificationID: id}}
	if _, err := e.svc.ReceiveNotification(e.t.Context(), "apple", domain.RawNotification{}); err != nil {
		e.t.Fatal(err)
	}
	return e.pub.ChannelNotifications[len(e.pub.ChannelNotifications)-1]
}

func TestSubscription_UnclaimedRefundAndReverseBothApply(t *testing.T) {
	e := newSubscriptionEnv(t)
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	refundAt, reverseAt := e.clock.Add(time.Hour), e.clock.Add(2*time.Hour)
	refundTx := tx
	refundTx.RevocationDate = &refundAt
	first := e.receiveStoreEvent("refund-1", "REFUND", refundTx, refundAt)
	second := e.receiveStoreEvent("reverse-1", "REFUND_REVERSED", tx, reverseAt)
	for _, id := range []string{first, second} {
		if err := e.svc.HandleChannelNotification(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	user := newUser()
	current := e.snapshot(tx, domain.SubscriptionActive)
	current.ObservedAt = e.clock
	e.store.tx, e.store.status = tx, current
	e.store.history = domain.StoreHistoryPage{Transactions: []domain.StoreTransaction{tx}}
	if _, _, err := e.svc.SubmitPurchase(t.Context(), user, "apple", "signed-jws"); err != nil {
		t.Fatal(err)
	}
	if got := e.subscription(user); got.Status != domain.SubscriptionActive || e.tier(user, "plan") != 2 || e.balance(user, "credits").Total != 5000 {
		t.Fatalf("批量认领退款和反转后应恢复：subscription=%+v tier=%d balance=%+v", got, e.tier(user, "plan"), e.balance(user, "credits"))
	}
	for _, notification := range e.env.store.ChannelNotifications() {
		if notification.Status != domain.NotificationDone {
			t.Fatalf("认领后的通知应完成：%+v", notification)
		}
	}
}

func TestSubscription_HistoryReverseRestoresBuckets(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(tx, domain.SubscriptionActive), nil, nil)
	refundAt := e.clock.Add(time.Hour)
	refundTx := tx
	refundTx.RevocationDate = &refundAt
	e.apply(user, e.snapshot(refundTx, domain.SubscriptionRevoked), nil, &domain.StoreEvent{Kind: "REFUND", Transaction: refundTx, ObservedAt: refundAt})
	if e.balance(user, "credits").Total != 0 {
		t.Fatal("退款应先收回额度")
	}
	reversedTx := tx
	reversedTx.SignedDate = refundAt.Add(time.Hour)
	current := e.snapshot(reversedTx, domain.SubscriptionActive)
	e.apply(user, current, &domain.StoreHistoryPage{Transactions: []domain.StoreTransaction{reversedTx}}, nil)
	if got := e.subscription(user); got.Status != domain.SubscriptionActive || e.tier(user, "plan") != 2 || e.balance(user, "credits").Total != 5000 {
		t.Fatalf("History 推导反转应恢复时段和桶：%+v", got)
	}
}

func TestSubscription_NewRefundAfterReverseApplies(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(tx, domain.SubscriptionActive), nil, nil)
	for i, kind := range []string{"REFUND", "REFUND_REVERSED", "REFUND"} {
		at := e.clock.Add(time.Duration(i+1) * time.Hour)
		eventTx := tx
		eventTx.SignedDate = at
		status := domain.SubscriptionActive
		if kind == "REFUND" {
			eventTx.RevocationDate = &at
			status = domain.SubscriptionRevoked
		}
		e.apply(user, e.snapshot(eventTx, status), nil, &domain.StoreEvent{Kind: kind, Transaction: eventTx, ObservedAt: at})
	}
	order := e.orders(user)[0]
	refund, err := e.env.store.RefundByKey(t.Context(), order.ID, "channel:"+tx.TransactionID)
	if err != nil {
		t.Fatal(err)
	}
	if refund.Status != domain.RefundSucceeded || refund.ReversedAt != nil || e.subscription(user).Status != domain.SubscriptionRevoked || e.tier(user, "plan") != 0 {
		t.Fatalf("反转后的新退款必须重新生效：refund=%+v subscription=%+v", refund, e.subscription(user))
	}
}

func TestSubscription_RevokedSnapshotOlderThanReverseIsIgnored(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(tx, domain.SubscriptionActive), nil, nil)
	refundAt := e.clock.Add(time.Hour)
	refundTx := tx
	refundTx.RevocationDate = &refundAt
	e.apply(user, e.snapshot(refundTx, domain.SubscriptionRevoked), nil, &domain.StoreEvent{Kind: "REFUND", Transaction: refundTx, ObservedAt: refundAt})
	reverseAt := refundAt
	e.apply(user, e.snapshot(tx, domain.SubscriptionActive), nil, &domain.StoreEvent{Kind: "REFUND_REVERSED", Transaction: tx, ObservedAt: reverseAt})
	stale := e.snapshot(refundTx, domain.SubscriptionRevoked)
	stale.ObservedAt = refundAt
	e.apply(user, stale, nil, nil)
	if got := e.subscription(user); got.Status != domain.SubscriptionActive || e.tier(user, "plan") != 2 || e.balance(user, "credits").Total != 5000 {
		t.Fatalf("较新的反转不能被旧撤销快照覆盖：%+v", got)
	}
}

func TestSubscription_ContinuityChecksWholeOrderChain(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	first := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), nil, nil)
	second := e.transaction("txn-2", e.clock.AddDate(0, 2, 0), e.clock.AddDate(0, 3, 0))
	third := e.transaction("txn-3", e.clock.AddDate(0, 3, 0), e.clock.AddDate(0, 4, 0))
	second.SignedDate, third.SignedDate = second.PurchaseDate, third.PurchaseDate
	e.apply(user, e.snapshot(third, domain.SubscriptionActive), &domain.StoreHistoryPage{Transactions: []domain.StoreTransaction{second, third}}, nil)
	allowances, err := e.env.store.ReadAllowancesBySource(t.Context(), domain.SourceSubscription, e.subscription(user).ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(allowances) != 2 {
		t.Fatalf("断档应结束旧计划并创建新计划：%+v", allowances)
	}
	latest := allowances[0]
	if allowances[1].AnchorAt.After(latest.AnchorAt) {
		latest = allowances[1]
	}
	if !latest.AnchorAt.Equal(second.PurchaseDate) || latest.Issued != 0 {
		t.Fatalf("断档后应从新周期重置且不发空档额度：%+v", latest)
	}
}

func TestSubscription_DeletedUserFirstTransactionOnlyRecordsFinance(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	order, err := e.svc.CreateOrder(t.Context(), user, domain.CreateOrderInput{ListingID: e.listing.ID, Quantity: 1, IdempotencyKey: newUser(),
		Client: domain.ClientContext{Platform: "ios", Channels: []string{"apple"}}})
	if err != nil {
		t.Fatal(err)
	}
	e.users.Live[user] = false
	if err := e.svc.DeleteUserData(t.Context(), user); err != nil {
		t.Fatal(err)
	}
	tx := e.transaction("txn-deleted", e.clock, e.clock.AddDate(0, 1, 0))
	tx.AppAccountToken = order.ID
	e.apply(user, e.snapshot(tx, domain.SubscriptionActive), nil, nil)
	sub := e.subscription(user)
	paid := e.orders(user)[0]
	if sub.DeletedAt == nil || sub.Status != domain.SubscriptionExpired || e.tier(user, "plan") != 0 || e.balance(user, "credits").Total != 0 {
		t.Fatalf("注销后的首条交易只能留下 tombstone：%+v", sub)
	}
	if paid.Status != domain.OrderPaid {
		t.Fatalf("财务订单：%+v", paid)
	}
}

func TestSubscription_PendingNotificationCanBeClaimed(t *testing.T) {
	e := newSubscriptionEnv(t)
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	id := e.receiveStoreEvent("notification-pending", "SUBSCRIBED", tx, e.clock)
	user := newUser()
	e.store.tx, e.store.status = tx, e.snapshot(tx, domain.SubscriptionActive)
	e.store.history = domain.StoreHistoryPage{Transactions: []domain.StoreTransaction{tx}}
	if _, _, err := e.svc.SubmitPurchase(t.Context(), user, "apple", "signed-jws"); err != nil {
		t.Fatal(err)
	}
	notification, err := e.env.store.GetNotification(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if notification.Status != domain.NotificationDone {
		t.Fatalf("pending 通知也应在提交购买时认领：%+v", notification)
	}
}

func TestSubscription_DetailOnlyIncludesRelatedIssues(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(tx, domain.SubscriptionActive), nil, nil)
	sub := e.subscription(user)
	for _, issue := range []*domain.Issue{
		{ID: newUser(), Kind: domain.IssueSubscriptionSyncFailed, DedupeKey: "subscription_sync_failed:" + sub.ID, UserID: user, Detail: "related"},
		{ID: newUser(), Kind: domain.IssueNotificationFailed, DedupeKey: "notification_failed:unrelated", UserID: user, Detail: "unrelated"},
	} {
		if _, err := e.env.store.RecordIssue(t.Context(), issue); err != nil {
			t.Fatal(err)
		}
	}
	detail, err := e.svc.SubscriptionDetail(t.Context(), sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Issues) != 1 || detail.Issues[0].Detail != "related" {
		t.Fatalf("订阅详情不能带出用户其它待处理：%+v", detail.Issues)
	}
}

func TestSubscription_FamilyRevokeIsNotARefund(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	tx := e.transaction("txn-family", e.clock, e.clock.AddDate(0, 1, 0))
	tx.Ownership = domain.OwnershipFamilyShared
	e.apply(user, e.snapshot(tx, domain.SubscriptionActive), nil, nil)
	revokedAt := e.clock.Add(time.Hour)
	revokedTx := tx
	revokedTx.RevocationDate = &revokedAt
	e.apply(user, e.snapshot(revokedTx, domain.SubscriptionRevoked), nil, &domain.StoreEvent{Kind: "REVOKE", Transaction: revokedTx, ObservedAt: revokedAt})
	order := e.orders(user)[0]
	if _, err := e.env.store.RefundByKey(t.Context(), order.ID, "channel:"+tx.TransactionID); !errors.Is(err, domain.ErrRefundNotFound) {
		t.Fatalf("家庭共享撤销不能生成退款：%v", err)
	}
	detail, err := e.svc.SubscriptionDetail(t.Context(), e.subscription(user).ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Revocations) != 1 || detail.Revocations[0].TransactionID != tx.TransactionID || !detail.Revocations[0].RevokedAt.Equal(revokedAt) {
		t.Fatalf("家庭共享撤销事实：%+v", detail.Revocations)
	}
	if e.tier(user, "plan") != 0 || e.balance(user, "credits").Total != 0 {
		t.Fatal("家庭共享撤销仍应收回权益")
	}
}

func TestSubscription_CurrentAndOldTransactionReversesStaySeparate(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	first := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	second := e.transaction("txn-2", e.clock.AddDate(0, 1, 0), e.clock.AddDate(0, 2, 0))
	currentReverseAt := second.SignedDate.Add(time.Hour)
	oldReverseAt := currentReverseAt.Add(time.Hour)
	currentReverse := second
	currentReverse.SignedDate = currentReverseAt
	oldReverse := first
	oldReverse.SignedDate = oldReverseAt
	for _, id := range []string{
		e.receiveStoreEvent("reverse-current", "REFUND_REVERSED", currentReverse, currentReverseAt),
		e.receiveStoreEvent("reverse-old", "REFUND_REVERSED", oldReverse, oldReverseAt),
	} {
		if err := e.svc.HandleChannelNotification(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), nil, nil)
	e.apply(user, e.snapshot(second, domain.SubscriptionActive), nil, nil)
	refundAt := e.clock.Add(time.Hour)
	refundTx := second
	refundTx.RevocationDate = &refundAt
	e.apply(user, e.snapshot(refundTx, domain.SubscriptionRevoked), nil, &domain.StoreEvent{Kind: "REFUND", Transaction: refundTx, ObservedAt: refundAt})
	current := e.snapshot(second, domain.SubscriptionActive)
	current.ObservedAt = second.SignedDate
	if err := e.svc.ApplyStoreState(t.Context(), domain.ApplyStoreStateInput{OwnerID: user, Current: &current,
		History: &domain.StoreHistoryPage{Transactions: []domain.StoreTransaction{first, second}}, ClaimUnclaimed: true}); err != nil {
		t.Fatal(err)
	}
	if got := e.subscription(user); got.Status != domain.SubscriptionActive || e.tier(user, "plan") != 2 || e.balance(user, "credits").Total != 5000 {
		t.Fatalf("旧交易反转不能覆盖当前交易的恢复：%+v tier=%d balance=%+v", got, e.tier(user, "plan"), e.balance(user, "credits"))
	}
}

func TestSubscription_MultipleGapsProjectEachPaidInterval(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	first := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), nil, nil)
	second := e.transaction("txn-2", *first.ExpiresDate, (*first.ExpiresDate).AddDate(0, 1, 0))
	third := e.transaction("txn-3", (*second.ExpiresDate).AddDate(0, 1, 0), (*second.ExpiresDate).AddDate(0, 2, 0))
	fourth := e.transaction("txn-4", *third.ExpiresDate, (*third.ExpiresDate).AddDate(0, 1, 0))
	fifth := e.transaction("txn-5", (*fourth.ExpiresDate).AddDate(0, 1, 0), (*fourth.ExpiresDate).AddDate(0, 2, 0))
	e.at(fifth.PurchaseDate.Add(time.Hour))
	e.apply(user, e.snapshot(fifth, domain.SubscriptionActive), &domain.StoreHistoryPage{Transactions: []domain.StoreTransaction{second, third, fourth, fifth}}, nil)
	allowances, err := e.env.store.ReadAllowancesBySource(t.Context(), domain.SourceSubscription, e.subscription(user).ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(allowances) != 3 {
		t.Fatalf("两个断档应产生三个发放计划：%+v", allowances)
	}
	slices.SortFunc(allowances, func(a, b *domain.Allowance) int { return a.AnchorAt.Compare(b.AnchorAt) })
	anchors := []time.Time{first.PurchaseDate, third.PurchaseDate, fifth.PurchaseDate}
	issued := []int{2, 2, 1}
	for i, allowance := range allowances {
		if !allowance.AnchorAt.Equal(anchors[i]) || allowance.Issued != issued[i] {
			t.Errorf("计划 %d 的付费区间：%+v", i, allowance)
		}
	}
	if got := e.balance(user, "credits").Total; got != 5000 {
		t.Fatalf("空档不能补额度：%d", got)
	}
}

func TestSubscription_ProductChangesUseEachIntervalsProduct(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	first := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), nil, nil)
	max := proMonthCard()
	max.Code, max.Kind = "plan_max_subscription", domain.ProductSubscription
	for i := range max.Grants {
		if max.Grants[i].Type == domain.GrantTier {
			max.Grants[i].Level = 3
		}
		if max.Grants[i].Type == domain.GrantQuota {
			max.Grants[i].Amount = 10000
		}
	}
	maxProduct := e.product(max)
	maxListing := &domain.Listing{ProductID: maxProduct.ID, Channel: "apple", ChannelApp: "com.example.app",
		ExternalRef: map[string]string{"productId": "max.monthly"}, PriceSource: domain.PriceChannel, Status: domain.ListingActive}
	if err := e.svc.CreateListing(t.Context(), maxListing); err != nil {
		t.Fatal(err)
	}
	second := e.transaction("txn-2", first.PurchaseDate.AddDate(0, 1, 0), first.PurchaseDate.AddDate(0, 2, 0))
	second.ProductRef = "max.monthly"
	third := e.transaction("txn-3", second.PurchaseDate.AddDate(0, 1, 0), second.PurchaseDate.AddDate(0, 2, 0))
	e.at(third.PurchaseDate.Add(time.Hour))
	e.apply(user, e.snapshot(third, domain.SubscriptionActive), &domain.StoreHistoryPage{Transactions: []domain.StoreTransaction{second, third}}, nil)
	allowances, err := e.env.store.ReadAllowancesBySource(t.Context(), domain.SourceSubscription, e.subscription(user).ID)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(allowances, func(a, b *domain.Allowance) int { return a.AnchorAt.Compare(b.AnchorAt) })
	if len(allowances) != 3 || allowances[0].Amount != 5000 || allowances[1].Amount != 10000 || allowances[2].Amount != 5000 {
		t.Fatalf("每个区间应使用当时商品的额度：%+v", allowances)
	}
	if e.tier(user, "plan") != 2 || e.balance(user, "credits").Total != 5000 {
		t.Fatalf("回到原商品后应按原商品恢复：tier=%d balance=%+v", e.tier(user, "plan"), e.balance(user, "credits"))
	}
}

func TestSubscription_ResetDoesNotReviveQuotaMissingFromPreviousProduct(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	first := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), nil, nil)
	withoutQuota := proMonthCard()
	withoutQuota.Code, withoutQuota.Kind = "plan_without_quota", domain.ProductSubscription
	withoutQuota.Grants = []domain.Grant{withoutQuota.Grants[0]}
	product := e.product(withoutQuota)
	listing := &domain.Listing{ProductID: product.ID, Channel: "apple", ChannelApp: "com.example.app",
		ExternalRef: map[string]string{"productId": "without-quota.monthly"}, PriceSource: domain.PriceChannel, Status: domain.ListingActive}
	if err := e.svc.CreateListing(t.Context(), listing); err != nil {
		t.Fatal(err)
	}
	second := e.transaction("txn-2", first.PurchaseDate.AddDate(0, 1, 0), first.PurchaseDate.AddDate(0, 2, 0))
	second.ProductRef = "without-quota.monthly"
	third := e.transaction("txn-3", second.PurchaseDate.AddDate(0, 1, 0), second.PurchaseDate.AddDate(0, 2, 0))
	e.at(third.PurchaseDate.Add(time.Hour))
	e.apply(user, e.snapshot(third, domain.SubscriptionActive), &domain.StoreHistoryPage{Transactions: []domain.StoreTransaction{second, third}}, nil)
	allowances, err := e.env.store.ReadAllowancesBySource(t.Context(), domain.SourceSubscription, e.subscription(user).ID)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(allowances, func(a, b *domain.Allowance) int { return a.AnchorAt.Compare(b.AnchorAt) })
	if len(allowances) != 2 || allowances[0].Issued != 1 || !allowances[0].EndsAt.Equal(second.PurchaseDate) || allowances[1].Issued != 1 {
		t.Fatalf("不含额度的区间不能复活旧计划：%+v", allowances)
	}
}

func TestSubscription_ResetLeavesLongIntervalDueForLaterCatchUp(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	first := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), nil, nil)
	history := []domain.StoreTransaction{}
	previousEnd := *first.ExpiresDate
	for i := 1; i <= 25; i++ {
		end := previousEnd.AddDate(0, 1, 0)
		history = append(history, e.transaction("txn-"+strconv.Itoa(i+1), previousEnd, end))
		previousEnd = end
	}
	final := e.transaction("txn-final", previousEnd.AddDate(0, 1, 0), previousEnd.AddDate(0, 2, 0))
	history = append(history, final)
	e.at(final.PurchaseDate.Add(time.Hour))
	e.apply(user, e.snapshot(final, domain.SubscriptionActive), &domain.StoreHistoryPage{Transactions: history}, nil)
	allowances, err := e.env.store.ReadAllowancesBySource(t.Context(), domain.SourceSubscription, e.subscription(user).ID)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(allowances, func(a, b *domain.Allowance) int { return a.AnchorAt.Compare(b.AnchorAt) })
	if allowances[0].Issued != 25 || allowances[0].Suspended {
		t.Fatalf("超过单批上限的旧区间必须继续可调度：%+v", allowances[0])
	}
	if _, err := e.svc.IssueDueAllowances(t.Context()); err != nil {
		t.Fatal(err)
	}
	allowances, err = e.env.store.ReadAllowancesBySource(t.Context(), domain.SourceSubscription, e.subscription(user).ID)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(allowances, func(a, b *domain.Allowance) int { return a.AnchorAt.Compare(b.AnchorAt) })
	if allowances[0].Issued != 26 {
		t.Fatalf("后续任务应补齐剩余周期：%+v", allowances[0])
	}
}

func TestSubscription_FinalResetPlanIsSuspendedWithoutAccess(t *testing.T) {
	for _, status := range []domain.SubscriptionStatus{domain.SubscriptionOnHold, domain.SubscriptionRevoked} {
		t.Run(string(status), func(t *testing.T) {
			e := newSubscriptionEnv(t)
			user := newUser()
			first := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
			e.apply(user, e.snapshot(first, domain.SubscriptionActive), nil, nil)
			second := e.transaction("txn-2", e.clock.AddDate(0, 2, 0), e.clock.AddDate(0, 3, 0))
			if status == domain.SubscriptionRevoked {
				second.RevocationDate = &second.PurchaseDate
			}
			e.apply(user, e.snapshot(second, status), nil, nil)
			allowances, err := e.env.store.ReadAllowancesBySource(t.Context(), domain.SourceSubscription, e.subscription(user).ID)
			if err != nil {
				t.Fatal(err)
			}
			latest := allowances[0]
			for _, allowance := range allowances {
				if allowance.AnchorAt.After(latest.AnchorAt) {
					latest = allowance
				}
			}
			if !latest.Suspended {
				t.Fatalf("最终 %s 区间必须暂停发放：%+v", status, latest)
			}
			due, err := e.env.store.DueAllowances(t.Context(), e.clock, 100)
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(due, latest.ID) {
				t.Fatalf("暂停计划不能被到期扫描选中：%v", due)
			}
		})
	}
}

func TestSubscription_RevokedEndedAtStaysAtRevocationAcrossSyncs(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	tx := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(tx, domain.SubscriptionActive), nil, nil)
	e.advance(5 * day)
	revokedAt := e.clock
	refundTx := tx
	refundTx.RevocationDate = &revokedAt
	refundTx.SignedDate = revokedAt
	e.apply(user, e.snapshot(refundTx, domain.SubscriptionRevoked), nil, &domain.StoreEvent{Kind: "REFUND", Transaction: refundTx, ObservedAt: revokedAt})
	for range 3 {
		e.advance(15 * day)
		resync := refundTx
		resync.SignedDate = e.clock
		e.apply(user, e.snapshot(resync, domain.SubscriptionRevoked), nil, nil)
	}
	sub := e.subscription(user)
	if sub.EndedAt == nil || !sub.EndedAt.Equal(revokedAt) {
		t.Fatalf("撤销的结束时间是撤销时刻，不随每次同步漂移：%v", sub.EndedAt)
	}
	if sub.NextSyncAt != nil {
		t.Fatalf("撤销超过 30 天后停止自动同步：%v", sub.NextSyncAt)
	}
}

func TestSubscription_RenewalCarryingPurchaseTokenCreatesRenewalOrder(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	o, err := e.svc.CreateOrder(t.Context(), user, domain.CreateOrderInput{ListingID: e.listing.ID, Quantity: 1,
		IdempotencyKey: newUser(), Client: domain.ClientContext{Platform: "ios", Version: "1.0.0", Channels: []string{"apple"}}})
	if err != nil {
		t.Fatal(err)
	}
	first := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	first.AppAccountToken = o.ID
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), &domain.StoreHistoryPage{Revision: "revision-1", Transactions: []domain.StoreTransaction{first}}, nil)
	// Apple 的续费交易沿用首购时的 appAccountToken。
	e.at(first.PurchaseDate.AddDate(0, 1, 0))
	second := e.transaction("txn-2", e.clock, e.clock.AddDate(0, 1, 0))
	second.AppAccountToken = o.ID
	e.apply(user, e.snapshot(second, domain.SubscriptionActive),
		&domain.StoreHistoryPage{ExpectedRevision: "revision-1", Revision: "revision-2", Transactions: []domain.StoreTransaction{second}}, nil)
	orders := e.orders(user)
	if len(orders) != 2 {
		t.Fatalf("续费另建一笔订单：%+v", orders)
	}
	for _, got := range orders {
		switch got.ChannelTxnID {
		case "txn-1":
			if got.ID != o.ID || got.Origin != domain.OrderOriginClient {
				t.Fatalf("首购回填预建订单：%+v", got)
			}
		case "txn-2":
			if got.ID == o.ID || got.Kind != domain.OrderKindRenewal || got.Origin != domain.OrderOriginChannel {
				t.Fatalf("续费是渠道产生的 renewal 订单：%+v", got)
			}
		default:
			t.Fatalf("多余的订单：%+v", got)
		}
	}
	if e.tier(user, "plan") != 2 || e.balance(user, "credits").Total != 5000 {
		t.Fatalf("续费周期照常发放：tier=%d quota=%d", e.tier(user, "plan"), e.balance(user, "credits").Total)
	}
}

func TestSubscription_ProductChangeDuringPagedHistoryProjectsAtEnd(t *testing.T) {
	e := newSubscriptionEnv(t)
	user := newUser()
	first := e.transaction("txn-1", e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, e.snapshot(first, domain.SubscriptionActive), &domain.StoreHistoryPage{Revision: "revision-1", Transactions: []domain.StoreTransaction{first}}, nil)
	max := proMonthCard()
	max.Code, max.Kind, max.Title = "plan_max_subscription", domain.ProductSubscription, "Max 订阅"
	for i := range max.Grants {
		if max.Grants[i].Type == domain.GrantTier {
			max.Grants[i].Level = 3
		}
		if max.Grants[i].Type == domain.GrantQuota {
			max.Grants[i].Amount = 10000
		}
	}
	maxProduct := e.product(max)
	if err := e.svc.CreateListing(t.Context(), &domain.Listing{ProductID: maxProduct.ID, Channel: "apple", ChannelApp: "com.example.app",
		ExternalRef: map[string]string{"productId": "max.monthly"}, PriceSource: domain.PriceChannel, Status: domain.ListingActive}); err != nil {
		t.Fatal(err)
	}
	e.advance(10 * day)
	second := e.transaction("txn-2", e.clock, e.clock.AddDate(0, 1, 0))
	second.ProductRef = "max.monthly"
	current := e.snapshot(second, domain.SubscriptionActive)
	e.apply(user, current, &domain.StoreHistoryPage{ExpectedRevision: "revision-1", Revision: "revision-2", HasMore: true}, nil)
	e.apply(user, current, &domain.StoreHistoryPage{ExpectedRevision: "revision-2", Revision: "revision-3", Transactions: []domain.StoreTransaction{second}}, nil)
	if e.tier(user, "plan") != 3 || e.balance(user, "credits").Total != 10000 {
		t.Fatalf("分页同步途中换档，最后一页按换档投影：tier=%d quota=%d", e.tier(user, "plan"), e.balance(user, "credits").Total)
	}
}

func TestChannelOptions_FollowListingRules(t *testing.T) {
	pay := &domaintest.Checkout{ChannelName: "wechatpay"}
	chs := domain.NewChannels([]domain.Channel{pay, &fakeStore{}}, []string{"wechatpay"})
	got := chs.Options()
	if len(got) != 2 || got[0].Name != "wechatpay" || got[1].Name != "apple" {
		t.Fatalf("Options 按登记顺序 = %+v", got)
	}
	w, a := got[0], got[1]
	if !w.Enabled || w.PriceSource != domain.PriceMerchant || w.RequiresApp || len(w.RefKeys) != 0 || !w.MerchantRefund ||
		!slices.Equal(w.Currencies, pay.Currencies()) ||
		!slices.Equal(w.ProductKinds, []domain.ProductKind{domain.ProductNonRenewing, domain.ProductConsumable, domain.ProductNonConsumable}) {
		t.Errorf("我方发起支付的渠道 = %+v", w)
	}
	if a.Enabled || a.PriceSource != domain.PriceChannel || !a.RequiresApp || len(a.Currencies) != 0 ||
		!slices.Equal(a.RefKeys, []domain.RefKey{{Key: domain.StoreProductRefKey}}) ||
		!slices.Equal(a.ProductKinds, []domain.ProductKind{domain.ProductSubscription}) {
		t.Errorf("商店渠道 = %+v", a)
	}
}
