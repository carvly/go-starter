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

func newPGService(t *testing.T, wrap ...func(*domain.Deps)) *pgEnv {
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
	d.Config = domain.Config{Location: loc, OrderTTL: 30 * time.Minute, RedeemPlatforms: []string{"web"}, Currency: "CNY"}
	for _, w := range wrap {
		w(&d)
	}
	svc := domain.NewService(d)
	domaintest.Define(svc)
	return &pgEnv{h: h, svc: svc, pub: pub, ch: ch}
}

func (e *pgEnv) sell(t *testing.T, p domain.Product, amount int64) *domain.Listing {
	t.Helper()
	p.Status = domain.ProductActive
	if err := e.svc.CreateProduct(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	l := &domain.Listing{ProductID: p.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		AmountCents: amount}
	if err := e.svc.CreateListing(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	return l
}

func (e *pgEnv) order(t *testing.T, user string, l *domain.Listing, qty int64) *domain.Order {
	t.Helper()
	o, err := e.svc.CreateOrder(t.Context(), user, domain.CreateOrderInput{ListingID: l.ID, Quantity: qty, IdempotencyKey: uuid.NewV7().String(),
		Client: domain.ClientContext{Platform: "web", OS: "macos"}})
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
	return domain.Product{Code: "pro_card", Kind: domain.ProductMembershipCard, Title: "专业版会员卡", Level: 2, Duration: "P1M"}
}

// terms 数用户的会员时长；segments 是用户的会员卡时段，按开始时间排序。
func (e *pgEnv) terms(t *testing.T, user string) int { return e.count(t, "membership_terms", user) }

func (e *pgEnv) cardSegments(t *testing.T, user string) [][2]time.Time {
	t.Helper()
	rows, err := e.h.Resolve(t.Context()).Query(t.Context(), `SELECT starts_at, ends_at FROM membership_segments
		WHERE user_id = $1 AND term_id IS NOT NULL ORDER BY starts_at`, user)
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
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// chained 检查卡的时段首尾相接、不重叠、不留空档。
func chained(t *testing.T, segs [][2]time.Time) {
	t.Helper()
	for i := 1; i < len(segs); i++ {
		if !segs[i][0].Equal(segs[i-1][1]) {
			t.Fatalf("第 %d 段从 %s 开始，上一段在 %s 结束：时段重叠或有空档", i+1, segs[i][0], segs[i-1][1])
		}
	}
}

// 并发确认同一笔支付只入账一次：订单行锁让后来的确认看到 paid，什么也不做。
func TestService_ConcurrentConfirmFulfillsOnce(t *testing.T) {
	e := newPGService(t)
	user := uuid.NewV7().String()
	o := e.order(t, user, e.sell(t, proCard(), 5800), 1)
	noErrors(t, parallel(8, func(int) error {
		return e.svc.ConfirmPayment(t.Context(), "wechatpay", o.ID, domain.PaymentResult{ChannelTxnID: "t1", AmountCents: 5800, Currency: "CNY", PaidAt: time.Now()})
	}))
	if n := e.terms(t, user); n != 1 {
		t.Fatalf("只放一份时长：%d", n)
	}
	if len(e.pub.Events) != 1 || e.pub.Events[0].Version != 1 {
		t.Fatalf("级别事件只发一次：%+v", e.pub.Events)
	}
}

// 同一用户并发买不同级别的卡：用户锁让重排排队，版本单调、最终级别是最高的，卡的时段首尾相接。
func TestService_ConcurrentPurchasesKeepSnapshotConsistent(t *testing.T) {
	e := newPGService(t)
	user := uuid.NewV7().String()
	var listings []*domain.Listing
	for level := 1; level <= 3; level++ {
		p := proCard()
		p.Code, p.Level = "card_"+string(rune('0'+level)), level
		listings = append(listings, e.sell(t, p, int64(1000*level)))
	}
	var orders []*domain.Order
	for _, l := range listings {
		orders = append(orders, e.order(t, user, l, 1))
	}
	// 低级别的卡在高级别生效之后入账会被判断拒绝（自动退款），这里只看快照和时间线的一致。
	noErrors(t, parallel(len(orders), func(i int) error {
		o := orders[i]
		return e.svc.ConfirmPayment(t.Context(), "wechatpay", o.ID, domain.PaymentResult{ChannelTxnID: "t-" + o.ID, AmountCents: o.AmountCents, Currency: "CNY", PaidAt: time.Now()})
	}))
	level, err := e.svc.Level(t.Context(), user)
	if err != nil || level != 3 {
		t.Fatalf("最终级别 = %d %v", level, err)
	}
	last := int64(0)
	for _, ev := range e.pub.Events {
		if ev.Version <= last {
			t.Fatalf("版本单调递增：%+v", e.pub.Events)
		}
		last = ev.Version
	}
	if e.pub.Events[len(e.pub.Events)-1].Level != 3 {
		t.Fatalf("最后一个事件是最终级别：%+v", e.pub.Events)
	}
	chained(t, e.cardSegments(t, user))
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
	if n := e.terms(t, user); n != 1 {
		t.Fatalf("只入账一次：%d 份时长", n)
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

// 同一用户同时买几张同级的卡：放置在用户锁里，几张卡首尾相接、不重叠。
func TestService_ConcurrentSameLevelCardsChain(t *testing.T) {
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
	segs := e.cardSegments(t, user)
	if len(segs) != 4 {
		t.Fatalf("四张卡四个时段：%d", len(segs))
	}
	chained(t, segs)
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

// 入账事务中途失败（发布级别事件失败）时整体回滚：订单仍是 pending，时长、时段、快照、变动记录都没写进去；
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
	for _, table := range []string{"membership_terms", "membership_segments", "membership_states", "membership_changes"} {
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
	if e.terms(t, user) != 1 || e.count(t, "membership_segments", user) != 1 {
		t.Fatal("重试后正常发放")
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
			Client: domain.ClientContext{Platform: "web", OS: "macos"}})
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

// payWhileUserLocked 先在另一个事务里锁住用户，再并发入账这几笔订单，等它们都卡在锁上之后放开：校验如果不在锁里，
// 几笔都会在锁外通过校验，竞态由此变得确定。
func (e *pgEnv) payWhileUserLocked(t *testing.T, user string, orders ...*domain.Order) {
	t.Helper()
	locked, release := make(chan struct{}), make(chan struct{})
	held := make(chan error, 1)
	go func() {
		held <- e.h.Run(t.Context(), func(ctx context.Context) error {
			if err := postgres.NewMembershipRepository(e.h).LockUser(ctx, user); err != nil {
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

// 同一用户的两笔订单并发入账：判断和放置都在用户锁里，后一笔看到前一笔放置的结果。先付的高级别卡生效后，同时入账的低级别卡
// 判断不通过，不发放、自动退款；不管谁先拿到锁，都不会出现低级别卡与高级别卡同时生效的时间线。
func TestService_ConcurrentLowerCardRechecksUnderUserLock(t *testing.T) {
	e := newPGService(t)
	user := uuid.NewV7().String()
	low, high := proCard(), proCard()
	low.Code, low.Level = "basic_card", 1
	lowOrder, highOrder := e.order(t, user, e.sell(t, low, 1000), 1), e.order(t, user, e.sell(t, high, 5800), 1)
	e.payWhileUserLocked(t, user, lowOrder, highOrder)
	refunds := e.systemRefunds(t, lowOrder, highOrder)
	level, err := e.svc.Level(t.Context(), user)
	if err != nil || level != 2 {
		t.Fatalf("高级别生效：%d %v", level, err)
	}
	// 低级别先入账：两张都发放，低级别排到高级别之后；高级别先入账：低级别不发放、退款。
	if n := e.terms(t, user); n+refunds != 2 {
		t.Fatalf("每笔要么放进时间线、要么退款：时长 %d 份，系统退款 %d 笔", n, refunds)
	}
	chained(t, e.cardSegments(t, user))
}
