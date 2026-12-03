//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
	"uuid"

	"app.local/internal/modules/billing"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
	"app.local/internal/modules/billing/events"
	"app.local/internal/modules/billing/postgres"
	"app.local/internal/platform/dbtx"
	"app.local/internal/platform/postgres/pgtest"
)

type pgEnv struct {
	h   *dbtx.Handle
	svc *domain.Service
	pub *domaintest.Publisher
	ch  *domaintest.Checkout
}

func newPGService(t *testing.T) *pgEnv {
	t.Helper()
	h := pgtest.Handle(t, billing.Migrations)
	pub := &domaintest.Publisher{}
	ch := &domaintest.Checkout{ChannelName: "wechatpay"}
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	d := postgres.Deps(h)
	d.Users, d.Publisher = domaintest.Users{}, pub
	d.Channels = domain.NewChannels([]domain.Channel{ch}, []string{"wechatpay"})
	d.Config = domain.Config{Location: loc, OrderTTL: 30 * time.Minute, RedeemPlatforms: []string{"web"}}
	svc := domain.NewService(d)
	return &pgEnv{h: h, svc: svc, pub: pub, ch: ch}
}

func (e *pgEnv) sell(t *testing.T, p domain.Product, amount int64) *domain.Listing {
	t.Helper()
	p.Status = domain.ProductActive
	if err := e.svc.CreateProduct(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	l := &domain.Listing{ProductID: p.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		Prices: []domain.Price{{Currency: "CNY", AmountCents: amount}}}
	if err := e.svc.CreateListing(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	return l
}

func (e *pgEnv) order(t *testing.T, user string, l *domain.Listing, qty int64) *domain.Order {
	t.Helper()
	o, err := e.svc.CreateOrder(t.Context(), user, domain.CreateOrderInput{ListingID: l.ID, Quantity: qty, IdempotencyKey: uuid.NewV7().String(),
		Client: domain.ClientContext{Platform: "web"}})
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func (e *pgEnv) pay(t *testing.T, o *domain.Order) {
	t.Helper()
	if err := e.svc.ConfirmPayment(t.Context(), "wechatpay", o.ID, domain.PaymentResult{ChannelTxnID: "t-" + o.ID, AmountCents: o.AmountCents, Currency: o.Currency, PaidAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

func parallel(n int, fn func(i int) error) []error {
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() { errs[i] = fn(i) })
	}
	wg.Wait()
	return errs
}

func noErrors(t *testing.T, errs []error) {
	t.Helper()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func proCard() domain.Product {
	return domain.Product{Code: "plan_pro_card", Kind: domain.ProductNonRenewing, Title: "Pro 月卡", Period: "P1M", Grants: []domain.Grant{
		{Type: domain.GrantTier, Group: "plan", Level: 2},
		{Type: domain.GrantQuota, Key: "credits", Amount: 3000, Per: "P1M"},
	}}
}

// 并发确认同一笔支付只入账一次：订单行锁让后来的确认看到 paid，什么也不做。
func TestService_ConcurrentConfirmFulfillsOnce(t *testing.T) {
	e := newPGService(t)
	user := uuid.NewV7().String()
	o := e.order(t, user, e.sell(t, proCard(), 5800), 1)
	noErrors(t, parallel(8, func(int) error {
		return e.svc.ConfirmPayment(t.Context(), "wechatpay", o.ID, domain.PaymentResult{ChannelTxnID: "t1", AmountCents: 5800, Currency: "CNY", PaidAt: time.Now()})
	}))
	bs, err := e.svc.Balances(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	if len(bs) != 1 || bs[0].Total != 3000 {
		t.Fatalf("只发放一次：%+v", bs)
	}
	if len(e.pub.Events) != 1 || e.pub.Events[0].Version != 1 {
		t.Fatalf("权益事件只发一次：%+v", e.pub.Events)
	}
}

func setupMeter(t *testing.T, e *pgEnv) {
	t.Helper()
	keys := domain.Product{Code: "meter_keys", Kind: domain.ProductNonRenewing, Title: "计量项引用的额度与档位组", Period: "P1M",
		Status: domain.ProductDraft, Grants: []domain.Grant{
			{Type: domain.GrantTier, Group: "plan", Level: 1},
			{Type: domain.GrantQuota, Key: "credits", Amount: 1, Per: "P1M"},
		}}
	if err := e.svc.CreateProduct(t.Context(), &keys); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CreateMeter(t.Context(), &domain.Meter{Code: "chat_tokens", Name: "对话", Unit: "token", QuotaKey: "credits", TierGroup: "plan"}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CreateRate(t.Context(), &domain.Rate{MeterCode: "chat_tokens", Credits: 1, PerUnits: 1, EffectiveFrom: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
}

// 同一个 usage_id 并发投递只扣一次；不同用量并发扣减，桶不会扣成负数，扣不到的记为欠额，总量守恒。
func TestService_ConcurrentUsage(t *testing.T) {
	e := newPGService(t)
	setupMeter(t, e)
	user := uuid.NewV7().String()
	e.pay(t, e.order(t, user, e.sell(t, proCard(), 5800), 1))

	dup := events.UsageRecorded{UsageID: uuid.NewV7().String(), UserID: user, Meter: "chat_tokens", Quantity: 100, OccurredAt: time.Now()}
	noErrors(t, parallel(10, func(int) error { return e.svc.RecordUsage(t.Context(), dup) }))
	bs, _ := e.svc.Balances(t.Context(), user)
	if bs[0].Total != 2900 {
		t.Fatalf("重复投递只扣一次：%+v", bs)
	}

	noErrors(t, parallel(40, func(int) error {
		return e.svc.RecordUsage(t.Context(), events.UsageRecorded{UsageID: uuid.NewV7().String(), UserID: user, Meter: "chat_tokens", Quantity: 100, OccurredAt: time.Now()})
	}))
	bs, _ = e.svc.Balances(t.Context(), user)
	if bs[0].Total != 0 || bs[0].Debt != 1100 {
		t.Fatalf("2900 被扣完，其余 1100 记为欠额：%+v", bs)
	}
	var allocated, overdraft int64
	if err := e.h.Resolve(t.Context()).QueryRow(t.Context(), `SELECT coalesce(sum(amount), 0) FROM quota_allocations`).Scan(&allocated); err != nil {
		t.Fatal(err)
	}
	if err := e.h.Resolve(t.Context()).QueryRow(t.Context(), `SELECT coalesce(sum(overdraft), 0) FROM quota_usages`).Scan(&overdraft); err != nil {
		t.Fatal(err)
	}
	if allocated != 3000 || overdraft != 1100 {
		t.Fatalf("扣减明细 %d + 欠额 %d 应当等于 3000 + 1100", allocated, overdraft)
	}
	// 新额度入账先还欠额。
	e.pay(t, e.order(t, user, e.sell(t, domain.Product{Code: "addon", Kind: domain.ProductConsumable, Title: "加油包",
		Grants: []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 2000}}}, 2500), 1))
	bs, _ = e.svc.Balances(t.Context(), user)
	if bs[0].Debt != 0 || bs[0].Total != 900 {
		t.Fatalf("加油包 2000 先还 1100 欠额：%+v", bs)
	}
}

// 定时任务的多个实例和入账同时发放同一个周期，周期桶按 (计划, 周期起点) 唯一，只发一次。
func TestService_ConcurrentAllowanceIssuesOncePerPeriod(t *testing.T) {
	e := newPGService(t)
	user := uuid.NewV7().String()
	e.pay(t, e.order(t, user, e.sell(t, proCard(), 5800), 3))
	noErrors(t, parallel(6, func(int) error {
		_, err := e.svc.IssueDueAllowances(t.Context())
		return err
	}))
	var n int
	if err := e.h.Resolve(t.Context()).QueryRow(t.Context(), `SELECT count(*) FROM quota_buckets WHERE kind = 'period'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("三个月的月卡此刻只发第一个周期：%d", n)
	}
}

// 同一用户并发买不同档位的月卡：快照行锁让重新计算排队，版本单调、最终级别是最高的。
func TestService_ConcurrentPurchasesKeepSnapshotConsistent(t *testing.T) {
	e := newPGService(t)
	user := uuid.NewV7().String()
	var listings []*domain.Listing
	for level := 1; level <= 4; level++ {
		p := proCard()
		p.Code = "plan_card_" + string(rune('0'+level))
		p.Grants[0].Level = level
		listings = append(listings, e.sell(t, p, int64(1000*level)))
	}
	var orders []*domain.Order
	for _, l := range listings {
		orders = append(orders, e.order(t, user, l, 1))
	}
	noErrors(t, parallel(len(orders), func(i int) error {
		o := orders[i]
		return e.svc.ConfirmPayment(t.Context(), "wechatpay", o.ID, domain.PaymentResult{ChannelTxnID: "t-" + o.ID, AmountCents: o.AmountCents, Currency: "CNY", PaidAt: time.Now()})
	}))
	level, err := e.svc.TierLevel(t.Context(), user, "plan")
	if err != nil || level != 4 {
		t.Fatalf("最终档位 = %d %v", level, err)
	}
	last := int64(0)
	for _, ev := range e.pub.Events {
		if ev.Version <= last {
			t.Fatalf("版本单调递增：%+v", e.pub.Events)
		}
		last = ev.Version
	}
	if e.pub.Events[len(e.pub.Events)-1].Level != 4 {
		t.Fatalf("最后一个事件是最终级别：%+v", e.pub.Events)
	}
}

// 通知和客户端轮询触发的查单同时确认同一笔支付：订单行锁让它们排队，只入账一次，通知照常记为 done。
func TestService_NotificationAndSyncFulfillOnce(t *testing.T) {
	e := newPGService(t)
	user := uuid.NewV7().String()
	o := e.order(t, user, e.sell(t, proCard(), 5800), 1)
	r := domain.PaymentResult{ChannelTxnID: "t1", AmountCents: 5800, Currency: "CNY", PaidAt: time.Now()}
	e.ch.Pay(o.Number(), r)
	for i := range 3 {
		if _, err := e.svc.ReceiveNotification(t.Context(), "wechatpay",
			e.ch.Notify(domain.Notification{NotificationID: "evt-" + string(rune('a'+i)), OrderNumber: o.Number(), Payment: &r}, true)); err != nil {
			t.Fatal(err)
		}
	}
	noErrors(t, parallel(6, func(i int) error {
		if i%2 == 0 {
			return e.svc.SyncOrder(t.Context(), o.ID)
		}
		return e.svc.HandleChannelNotification(t.Context(), e.pub.ChannelNotifications[i/2])
	}))
	bs, err := e.svc.Balances(t.Context(), user)
	if err != nil || len(bs) != 1 || bs[0].Total != 3000 {
		t.Fatalf("只入账一次：%+v %v", bs, err)
	}
	var done int
	if err := e.h.Resolve(t.Context()).QueryRow(t.Context(), `SELECT count(*) FROM channel_notifications WHERE status = 'done'`).Scan(&done); err != nil {
		t.Fatal(err)
	}
	if done != 3 {
		t.Fatalf("三条通知都处理完：%d", done)
	}
}

// 金额不符时入账在 savepoint 里回滚，通知的 failed 状态照常提交。
func TestService_MismatchedNotificationIsFailedNotPaid(t *testing.T) {
	e := newPGService(t)
	o := e.order(t, uuid.NewV7().String(), e.sell(t, proCard(), 5800), 1)
	r := domain.PaymentResult{ChannelTxnID: "t1", AmountCents: 1, Currency: "CNY", PaidAt: time.Now()}
	if _, err := e.svc.ReceiveNotification(t.Context(), "wechatpay", e.ch.Notify(domain.Notification{NotificationID: "evt", OrderNumber: o.Number(), Payment: &r}, true)); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.HandleChannelNotification(t.Context(), e.pub.ChannelNotifications[0]); err != nil {
		t.Fatal(err)
	}
	var status, reason, orderStatus string
	if err := e.h.Resolve(t.Context()).QueryRow(t.Context(), `SELECT status, error FROM channel_notifications`).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	if err := e.h.Resolve(t.Context()).QueryRow(t.Context(), `SELECT status FROM orders WHERE id = $1`, o.ID).Scan(&orderStatus); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || reason == "" || orderStatus != "pending" {
		t.Fatalf("通知 %s（%s），订单 %s", status, reason, orderStatus)
	}
}

// 同一用户同时买几张同档位的月卡：读时段、算续接起点之前先锁住这个档位组，几张卡首尾相接、不重叠，每张卡的发放计划
// 在自己的时段里发，此刻只发第一张卡的第一个周期。
func TestService_ConcurrentSameTierCardsChain(t *testing.T) {
	e := newPGService(t)
	user := uuid.NewV7().String()
	l := e.sell(t, proCard(), 5800)
	var orders []*domain.Order
	for range 4 {
		orders = append(orders, e.order(t, user, l, 1))
	}
	noErrors(t, parallel(len(orders), func(i int) error {
		o := orders[i]
		return e.svc.ConfirmPayment(t.Context(), "wechatpay", o.ID, domain.PaymentResult{ChannelTxnID: "t-" + o.ID, AmountCents: o.AmountCents, Currency: "CNY", PaidAt: time.Now()})
	}))
	rows, err := e.h.Resolve(t.Context()).Query(t.Context(), `SELECT starts_at, ends_at FROM entitlement_segments WHERE user_id = $1 ORDER BY starts_at`, user)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var prevEnd time.Time
	n := 0
	for rows.Next() {
		var start, end time.Time
		if err := rows.Scan(&start, &end); err != nil {
			t.Fatal(err)
		}
		if n > 0 && !start.Equal(prevEnd) {
			t.Fatalf("第 %d 张卡从 %s 开始，上一张在 %s 结束：时段重叠或有空档", n+1, start, prevEnd)
		}
		prevEnd, n = end, n+1
	}
	if err := rows.Err(); err != nil || n != 4 {
		t.Fatalf("四张卡四个时段：%d %v", n, err)
	}
	bs, err := e.svc.Balances(t.Context(), user)
	if err != nil || len(bs) != 1 || bs[0].Total != 3000 {
		t.Fatalf("此刻只发第一张卡的第一个周期：%+v %v", bs, err)
	}
}

// count 数 user 在表里的行。
func (e *pgEnv) count(t *testing.T, table, user string) int {
	t.Helper()
	var n int
	if err := e.h.Resolve(t.Context()).QueryRow(t.Context(), `SELECT count(*) FROM `+table+` WHERE user_id = $1`, user).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// 入账事务中途失败（最后一步发布权益事件失败）时整体回滚：订单仍是 pending，时段、发放计划、额度桶都没写进去；
// 通知仍是 pending，重试后正常入账。
func TestService_ConfirmRollsBackOnFailure(t *testing.T) {
	e := newPGService(t)
	user := uuid.NewV7().String()
	o := e.order(t, user, e.sell(t, proCard(), 5800), 1)
	r := domain.PaymentResult{ChannelTxnID: "t1", AmountCents: 5800, Currency: "CNY", PaidAt: time.Now()}
	if _, err := e.svc.ReceiveNotification(t.Context(), "wechatpay", e.ch.Notify(domain.Notification{NotificationID: "n1", OrderNumber: o.Number(), Payment: &r}, true)); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("queue unavailable")
	e.pub.Err = boom
	if err := e.svc.HandleChannelNotification(t.Context(), e.pub.ChannelNotifications[0]); !errors.Is(err, boom) {
		t.Fatalf("发布失败时返回错误交给队列重试：%v", err)
	}
	var status, notification string
	if err := e.h.Resolve(t.Context()).QueryRow(t.Context(), `SELECT status FROM orders WHERE id = $1`, o.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if err := e.h.Resolve(t.Context()).QueryRow(t.Context(), `SELECT status FROM channel_notifications`).Scan(&notification); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"entitlement_segments", "entitlement_states", "quota_allowances", "quota_buckets"} {
		if n := e.count(t, table, user); n != 0 {
			t.Errorf("回滚后 %s 还有 %d 行", table, n)
		}
	}
	if status != "pending" || notification != "pending" {
		t.Fatalf("回滚后订单 %s、通知 %s", status, notification)
	}

	e.pub.Err = nil
	if err := e.svc.HandleChannelNotification(t.Context(), e.pub.ChannelNotifications[0]); err != nil {
		t.Fatal(err)
	}
	bs, err := e.svc.Balances(t.Context(), user)
	if err != nil || len(bs) != 1 || bs[0].Total != 3000 || e.count(t, "entitlement_segments", user) != 1 {
		t.Fatalf("重试后正常发放：%+v %v", bs, err)
	}
}

// 同一个 Idempotency-Key 并发下单：唯一约束让后到的读出已建的订单，大家拿到同一笔订单，库里只有一行。
func TestService_ConcurrentSameIdempotencyKey(t *testing.T) {
	e := newPGService(t)
	user := uuid.NewV7().String()
	l := e.sell(t, proCard(), 5800)
	ids := make([]string, 8)
	noErrors(t, parallel(len(ids), func(i int) error {
		o, err := e.svc.CreateOrder(t.Context(), user, domain.CreateOrderInput{ListingID: l.ID, Quantity: 1, IdempotencyKey: "same-key",
			Client: domain.ClientContext{Platform: "web"}})
		if err == nil {
			ids[i] = o.ID
		}
		return err
	}))
	for _, id := range ids[1:] {
		if id != ids[0] {
			t.Fatalf("同一笔订单：%v", ids)
		}
	}
	if n := e.count(t, "orders", user); n != 1 {
		t.Fatalf("只有一行订单：%d", n)
	}
}

// 并发发起退款：锁住订单后预留金额，合计永远不超过实付；同一个 Key 只建一笔。
func TestService_ConcurrentRefundsNeverExceedPaid(t *testing.T) {
	e := newPGService(t)
	o := e.order(t, uuid.NewV7().String(), e.sell(t, proCard(), 5800), 1)
	e.pay(t, o)
	errs := parallel(6, func(i int) error {
		key := uuid.NewV7().String()
		if i%2 == 0 {
			key = "same"
		}
		_, err := e.svc.RefundOrder(t.Context(), domain.RefundInput{OrderID: o.ID, AmountCents: 2000, Reason: "r", IdempotencyKey: key})
		return err
	})
	for _, err := range errs {
		if err != nil && !errors.Is(err, domain.ErrRefundExceedsRefundable) {
			t.Fatal(err)
		}
	}
	rs, err := e.svc.OrderRefunds(t.Context(), o.ID)
	if err != nil {
		t.Fatal(err)
	}
	same := 0
	for _, r := range rs {
		if r.IdempotencyKey == "same" {
			same++
		}
	}
	// 2000 × 2 ≤ 5800 < 2000 × 3：不管先后，只建成 2 笔；同一个 Key 最多一笔。
	if len(rs) != 2 || same > 1 {
		t.Fatalf("退款单：%d 笔，其中同一个 Key %d 笔", len(rs), same)
	}
}

// 升级、原卡退款、联动收回在真实的锁和约束下跑通：升级订单的差价按剩余时长退回，档位全部收回。
func TestService_UpgradeThenCardRefundCascades(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	user := uuid.NewV7().String()
	card := e.order(t, user, e.sell(t, proCard(), 5800), 1)
	e.pay(t, card)
	maxCard := proCard()
	maxCard.Code, maxCard.Title = "plan_max_card", "Max 月卡"
	maxCard.Grants = []domain.Grant{{Type: domain.GrantTier, Group: "plan", Level: 3}, {Type: domain.GrantQuota, Key: "credits", Amount: 20000, Per: "P1M"}}
	u := e.order(t, user, e.sell(t, maxCard, 9800), 1)
	if u.Kind != domain.OrderKindUpgrade || u.AmountCents <= 0 || u.AmountCents > 4000 {
		t.Fatalf("升级订单：%+v", u)
	}
	e.pay(t, u)
	if lvl, err := e.svc.TierLevel(ctx, user, "plan"); err != nil || lvl != 3 {
		t.Fatalf("升级后：%d %v", lvl, err)
	}
	if _, err := e.svc.RefundOrder(ctx, domain.RefundInput{OrderID: card.ID, Reason: "r", IdempotencyKey: "k"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(e.pub.Refunds); i++ {
		if err := e.svc.ProcessRefund(ctx, e.pub.Refunds[i]); err != nil {
			t.Fatal(err)
		}
	}
	if lvl, err := e.svc.TierLevel(ctx, user, "plan"); err != nil || lvl != 0 {
		t.Fatalf("原卡退款后升级一起收回：%d %v", lvl, err)
	}
	rs, err := e.svc.OrderRefunds(ctx, u.ID)
	if err != nil || len(rs) != 1 || rs[0].Initiator != domain.RefundBySystem || rs[0].Status != domain.RefundSucceeded {
		t.Fatalf("升级订单的联动退款：%+v %v", rs, err)
	}
	if b, err := e.svc.Available(ctx, user, "credits"); err != nil || b != 0 {
		t.Fatalf("额度全部作废：%d %v", b, err)
	}
}

// payWhileUserLocked 先在另一个事务里锁住用户，再并发入账这几笔订单，等它们都卡在锁上之后放开：校验如果不在锁里，
// 几笔都会在锁外通过校验，竞态由此变得确定。
func (e *pgEnv) payWhileUserLocked(t *testing.T, user string, orders ...*domain.Order) {
	t.Helper()
	locked, release := make(chan struct{}), make(chan struct{})
	held := make(chan error, 1)
	go func() {
		held <- e.h.Run(t.Context(), func(ctx context.Context) error {
			if err := postgres.NewEntitlementRepository(e.h).LockUser(ctx, user); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	done := make(chan []error, 1)
	go func() {
		done <- parallel(len(orders), func(i int) error {
			o := orders[i]
			return e.svc.ConfirmPayment(t.Context(), "wechatpay", o.ID, domain.PaymentResult{ChannelTxnID: "t-" + o.ID, AmountCents: o.AmountCents, Currency: o.Currency, PaidAt: time.Now()})
		})
	}()
	time.Sleep(500 * time.Millisecond)
	close(release)
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	noErrors(t, <-done)
}

// systemRefunds 是用户这几笔订单上系统发起的退款数。
func (e *pgEnv) systemRefunds(t *testing.T, orders ...*domain.Order) int {
	t.Helper()
	n := 0
	for _, o := range orders {
		rs, err := e.svc.OrderRefunds(t.Context(), o.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rs {
			if r.Initiator == domain.RefundBySystem {
				n++
			}
		}
	}
	return n
}

// 同一用户的两笔订单并发入账：校验和发放都在用户锁里，后一笔看到前一笔发放的结果。同一个买断商品只发放一次，另一笔自动退款。
func TestService_ConcurrentNonConsumableDeliversOnce(t *testing.T) {
	e := newPGService(t)
	user := uuid.NewV7().String()
	l := e.sell(t, domain.Product{Code: "templates", Kind: domain.ProductNonConsumable, Title: "模板包",
		Grants: []domain.Grant{{Type: domain.GrantFeature, Key: "templates"}}}, 1200)
	a, b := e.order(t, user, l, 1), e.order(t, user, l, 1)
	e.payWhileUserLocked(t, user, a, b)
	if n := e.systemRefunds(t, a, b); n != 1 {
		t.Fatalf("只发放一笔，另一笔自动退款：系统退款 %d 笔", n)
	}
}

// 两笔升到同一档位的升级订单并发入账：只生效一笔，另一笔因当前档位已不低于目标而自动退款。
func TestService_ConcurrentUpgradesDeliverOnce(t *testing.T) {
	e := newPGService(t)
	user := uuid.NewV7().String()
	card := e.order(t, user, e.sell(t, proCard(), 5800), 1)
	e.pay(t, card)
	maxCard := proCard()
	maxCard.Code, maxCard.Title = "plan_max_card", "Max 月卡"
	maxCard.Grants = []domain.Grant{{Type: domain.GrantTier, Group: "plan", Level: 3}}
	l := e.sell(t, maxCard, 9800)
	a, b := e.order(t, user, l, 1), e.order(t, user, l, 1)
	if a.Kind != domain.OrderKindUpgrade || b.Kind != domain.OrderKindUpgrade {
		t.Fatalf("两笔都是升级订单：%s %s", a.Kind, b.Kind)
	}
	e.payWhileUserLocked(t, user, a, b)
	if n := e.systemRefunds(t, a, b); n != 1 {
		t.Fatalf("只生效一笔，另一笔自动退款：系统退款 %d 笔", n)
	}
}

// 原卡和它上面的升级订单同时退款成功：两边都先拿用户锁再锁订单，不会一边持有订单锁等用户锁、另一边持有用户锁等订单锁
// （联动收回要锁升级订单）。原卡的退款先排到用户锁上，放开后它先联动收回，升级订单的退款随后完成。
func TestService_ConcurrentCardAndUpgradeRefundsDoNotDeadlock(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	user := uuid.NewV7().String()
	card := e.order(t, user, e.sell(t, proCard(), 5800), 1)
	e.pay(t, card)
	maxCard := proCard()
	maxCard.Code, maxCard.Title = "plan_max_card", "Max 月卡"
	maxCard.Grants = []domain.Grant{{Type: domain.GrantTier, Group: "plan", Level: 3}, {Type: domain.GrantQuota, Key: "credits", Amount: 20000, Per: "P1M"}}
	u := e.order(t, user, e.sell(t, maxCard, 9800), 1)
	e.pay(t, u)
	cardRefund, err := e.svc.RefundOrder(ctx, domain.RefundInput{OrderID: card.ID, Reason: "r", IdempotencyKey: "card"})
	if err != nil {
		t.Fatal(err)
	}
	upRefund, err := e.svc.RefundOrder(ctx, domain.RefundInput{OrderID: u.ID, AmountCents: 1, Reason: "r", IdempotencyKey: "up"})
	if err != nil {
		t.Fatal(err)
	}

	locked, release := make(chan struct{}), make(chan struct{})
	held := make(chan error, 1)
	go func() {
		held <- e.h.Run(ctx, func(ctx context.Context) error {
			if err := postgres.NewEntitlementRepository(e.h).LockUser(ctx, user); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	results := make(chan error, 2)
	go func() { results <- e.svc.ProcessRefund(ctx, cardRefund.ID) }()
	time.Sleep(300 * time.Millisecond)
	go func() { results <- e.svc.ProcessRefund(ctx, upRefund.ID) }()
	time.Sleep(300 * time.Millisecond)
	close(release)
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	noErrors(t, []error{<-results, <-results})
	for _, id := range []string{cardRefund.ID, upRefund.ID} {
		if r, err := e.svc.Refund(ctx, id); err != nil || r.Status != domain.RefundSucceeded {
			t.Fatalf("退款成功：%+v %v", r, err)
		}
	}
}
