package domain_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
)

// order 下一笔 pending 订单（已预下单）。
func (e *env) order(userID string, l *domain.Listing, qty int64) *domain.Order {
	e.t.Helper()
	o, err := e.svc.CreateOrder(e.t.Context(), userID, domain.CreateOrderInput{ListingID: l.ID, Quantity: qty, IdempotencyKey: newUser(), Client: webClient})
	if err != nil {
		e.t.Fatalf("CreateOrder: %v", err)
	}
	return o
}

func (e *env) orderStatus(o *domain.Order) domain.OrderStatus {
	e.t.Helper()
	got, err := e.svc.Order(e.t.Context(), o.UserID, o.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return got.Status
}

func (e *env) paidBy(o *domain.Order, txn string) domain.PaymentResult {
	return domain.PaymentResult{ChannelTxnID: txn, AmountCents: o.AmountCents, Currency: o.Currency, PaidAt: e.clock}
}

// notify 把一条支付成功的通知送进来，返回应答。
func (e *env) notify(eventID string, o *domain.Order, r domain.PaymentResult) domain.NotificationAck {
	e.t.Helper()
	ack, err := e.svc.ReceiveNotification(e.t.Context(), "wechatpay",
		e.pay.Notify(domain.Notification{NotificationID: eventID, OrderNumber: o.Number(), Payment: &r}, true))
	if err != nil {
		e.t.Fatal(err)
	}
	return ack
}

// drain 处理收件箱里入队的全部通知，返回最后一个错误。
func (e *env) drain() error {
	var last error
	for _, id := range e.pub.ChannelNotifications {
		if err := e.svc.HandleChannelNotification(e.t.Context(), id); err != nil {
			last = err
		}
	}
	return last
}

func TestNotification_PaysOnceAndAcks(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	o := e.order(user, e.listing(e.product(topup100()), 100), 3)
	r := e.paidBy(o, "t1")
	for range 2 {
		if ack := e.notify("evt-1", o, r); ack.Status != http.StatusNoContent {
			t.Fatalf("验签通过、入库后应答成功：%+v", ack)
		}
	}
	if len(e.pub.ChannelNotifications) != 1 {
		t.Fatalf("渠道重发的同一条通知只入库、入队一次：%v", e.pub.ChannelNotifications)
	}
	if e.orderStatus(o) != domain.OrderPending {
		t.Fatal("入库时不入账，由 worker 处理")
	}
	// 同一笔支付的另一条通知（渠道换了 NotificationID 重发）也只入账一次。
	e.notify("evt-2", o, r)
	if err := e.drain(); err != nil {
		t.Fatal(err)
	}
	if err := e.drain(); err != nil {
		t.Fatal("处理完的通知再执行什么也不做：", err)
	}
	if e.orderStatus(o) != domain.OrderPaid || e.balance(user, "credits").Total != 300 {
		t.Fatalf("入账一次：%+v", e.balance(user, "credits"))
	}
	for _, ev := range e.store.ChannelNotifications() {
		if ev.Status != domain.NotificationDone || ev.ProcessedAt == nil {
			t.Errorf("通知处理完：%+v", ev)
		}
	}
}

func TestNotification_InvalidSignatureIsNotStored(t *testing.T) {
	e := newEnv(t)
	o := e.order(newUser(), e.listing(e.product(topup100()), 100), 1)
	ack, err := e.svc.ReceiveNotification(t.Context(), "wechatpay",
		e.pay.Notify(domain.Notification{NotificationID: "evt-1", OrderNumber: o.Number(), Payment: new(e.paidBy(o, "t1"))}, false))
	if err != nil || ack.Status != http.StatusInternalServerError {
		t.Fatalf("验签失败按渠道的失败应答：%+v %v", ack, err)
	}
	if len(e.store.ChannelNotifications()) != 0 || len(e.pub.ChannelNotifications) != 0 {
		t.Fatal("验签失败不落库")
	}
	// alipay 已实现但没有启用。
	_, err = e.svc.ReceiveNotification(t.Context(), "alipay", e.pay.Notify(domain.Notification{NotificationID: "x"}, true))
	wantIs(t, err, domain.ErrUnknownChannel)
}

func TestNotification_MismatchNeedsManualHandling(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	l := e.listing(e.product(topup100()), 100)
	o := e.order(user, l, 1)
	wrong := e.paidBy(o, "t1")
	wrong.AmountCents = 1
	e.notify("evt-1", o, wrong)
	if err := e.drain(); err != nil {
		t.Fatal("金额不符不重试：", err)
	}
	ev := e.store.ChannelNotifications()[0]
	if ev.Status != domain.NotificationFailed || ev.Error == "" || e.orderStatus(o) != domain.OrderPending {
		t.Fatalf("金额不符不入账，记为 failed：%+v", ev)
	}

	// 已被另一笔交易支付过的订单再收到一笔支付：重复支付，要退款。
	o2 := e.order(user, l, 1)
	e.notify("evt-2", o2, e.paidBy(o2, "t2"))
	e.notify("evt-3", o2, e.paidBy(o2, "t3"))
	if err := e.drain(); err != nil {
		t.Fatal(err)
	}
	var failed int
	for _, ev := range e.store.ChannelNotifications() {
		if ev.Status == domain.NotificationFailed {
			failed++
		}
	}
	if failed != 2 || e.orderStatus(o2) != domain.OrderPaid {
		t.Fatalf("第二笔支付记为 failed：%d", failed)
	}
	if kinds := e.issueKinds(); !slices.Contains(kinds, domain.IssueDuplicatePayment) || !slices.Contains(kinds, domain.IssueNotificationFailed) {
		t.Fatalf("重复支付记为 duplicate_payment（要退款），金额不符记为 notification_failed：%v", kinds)
	}
}

// 查单拿到的是已经被另一笔交易支付过的订单（读到 pending 之后另一笔先入账）：记 duplicate_payment，不交给任务重试后
// 悄悄消失。
func TestConfirmQueried_DuplicatePaymentIsRecorded(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	o := e.order(user, e.listing(e.product(topup100()), 100), 1)
	if err := e.svc.ConfirmPayment(t.Context(), "wechatpay", o.ID, e.paidBy(o, "t1")); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ConfirmQueried(t.Context(), o, e.paidBy(o, "t2")); err != nil {
		t.Fatalf("记下待处理后不再重试：%v", err)
	}
	issues := e.store.Issues()
	if len(issues) != 1 || issues[0].Kind != domain.IssueDuplicatePayment || issues[0].OrderID != o.ID {
		t.Fatalf("待处理：%+v", issues)
	}
}

func TestNotification_UnknownOrderRetriesThenFails(t *testing.T) {
	e := newEnv(t)
	ghost := &domain.Order{ID: newUser(), AmountCents: 100, Currency: "CNY"}
	e.notify("evt-1", ghost, e.paidBy(ghost, "t1"))
	wantIs(t, e.drain(), domain.ErrOrderNotFound)
	if e.store.ChannelNotifications()[0].Status != domain.NotificationPending {
		t.Fatal("找不到订单先交给队列重试")
	}
	e.advance(25 * time.Hour)
	if err := e.drain(); err != nil {
		t.Fatal(err)
	}
	if ev := e.store.ChannelNotifications()[0]; ev.Status != domain.NotificationFailed {
		t.Fatalf("超过 24 小时记为 failed：%+v", ev)
	}
}

func TestNotification_NonPaymentIsDone(t *testing.T) {
	e := newEnv(t)
	o := e.order(newUser(), e.listing(e.product(topup100()), 100), 1)
	if _, err := e.svc.ReceiveNotification(t.Context(), "wechatpay", e.pay.Notify(domain.Notification{NotificationID: "evt-1", OrderNumber: o.Number()}, true)); err != nil {
		t.Fatal(err)
	}
	if err := e.drain(); err != nil {
		t.Fatal(err)
	}
	if ev := e.store.ChannelNotifications()[0]; ev.Status != domain.NotificationDone || e.orderStatus(o) != domain.OrderPending {
		t.Fatalf("非支付成功的通知什么也不做：%+v", ev)
	}
}

func TestPurgeChannelNotifications_KeepsFailedAndRecent(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	l := e.listing(e.product(topup100()), 100)
	old, bad := e.order(user, l, 1), e.order(user, l, 1)
	e.notify("evt-old", old, e.paidBy(old, "t1"))
	wrong := e.paidBy(bad, "t2")
	wrong.AmountCents = 1
	e.notify("evt-bad", bad, wrong)
	if err := e.drain(); err != nil {
		t.Fatal(err)
	}
	e.advance(181 * 24 * time.Hour)
	recent := e.order(user, l, 1)
	e.notify("evt-recent", recent, e.paidBy(recent, "t3"))
	if err := e.drain(); err != nil {
		t.Fatal(err)
	}
	n, err := e.svc.PurgeChannelNotifications(t.Context())
	if err != nil || n != 1 {
		t.Fatalf("只删处理完 180 天以上的：%d %v", n, err)
	}
	if got := len(e.store.ChannelNotifications()); got != 2 {
		t.Fatalf("failed 的和新的保留：%d", got)
	}
}

func TestCloseExpiredOrders(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	l := e.listing(e.product(topup100()), 100)
	unpaid, unpaid2, paid := e.order(user, l, 1), e.order(user, l, 3), e.order(user, l, 2)
	e.pay.Pay(paid.Number(), e.paidBy(paid, "t-paid"))
	e.advance(31 * time.Minute)
	fresh := e.order(user, l, 4)

	n, err := e.runOrderSweep()
	if err != nil || n != 3 {
		t.Fatalf("处理三笔过期订单：%d %v", n, err)
	}
	if e.orderStatus(unpaid) != domain.OrderClosed || e.orderStatus(unpaid2) != domain.OrderClosed ||
		e.orderStatus(paid) != domain.OrderPaid || e.orderStatus(fresh) != domain.OrderPending {
		t.Fatal("未付的关单，已付的入账，没过期的不动")
	}
	if len(e.pay.Closed) != 2 || e.pay.Queries != 3 {
		t.Fatalf("每笔过期订单查一次单，未付的再关一次：关单 %v，查单 %d 次", e.pay.Closed, e.pay.Queries)
	}
	if e.balance(user, "credits").Total != 200 {
		t.Fatalf("已付的入账：%+v", e.balance(user, "credits"))
	}
}

// 渠道里没有这笔订单（预下单没成功）时不调关单，只关本地订单。
func TestCloseExpiredOrders_SkipsOrdersUnknownToChannel(t *testing.T) {
	e := newEnv(t)
	l := e.listing(e.product(topup100()), 100)
	e.pay.Err = errors.New("timeout")
	_, err := e.svc.CreateOrder(t.Context(), newUser(), domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k", Client: webClient})
	wantIs(t, err, domain.ErrPaymentFailed)
	e.pay.Err = nil
	e.advance(31 * time.Minute)
	if n, err := e.runOrderSweep(); err != nil || n != 1 || len(e.pay.Closed) != 0 || e.pay.Queries != 1 {
		t.Fatalf("查一次单，不调关单：%d %v %v，查单 %d 次", n, err, e.pay.Closed, e.pay.Queries)
	}
}

func TestCloseExpiredOrders_PaidWhileClosing(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	o := e.order(user, e.listing(e.product(topup100()), 100), 1)
	e.pay.PayDuringClose = new(e.paidBy(o, "t-late"))
	e.advance(31 * time.Minute)
	if n, err := e.runOrderSweep(); err == nil || n != 0 || e.orderStatus(o) != domain.OrderPending {
		t.Fatalf("关单失败时这一轮不关本地订单：%d %v", n, err)
	}
	e.advance(time.Minute)
	if n, err := e.runOrderSweep(); err != nil || n != 1 {
		t.Fatalf("下一轮：%d %v", n, err)
	}
	if e.orderStatus(o) != domain.OrderPaid || e.balance(user, "credits").Total != 100 {
		t.Fatal("下一轮重新查单，查到已支付就入账")
	}
}

func TestCloseExpiredOrders_SkipsFailures(t *testing.T) {
	e := newEnv(t)
	l := e.listing(e.product(topup100()), 100)
	o := e.order(newUser(), l, 1)
	e.pay.QueryErr = errors.New("timeout")
	e.advance(31 * time.Minute)
	n, err := e.runOrderSweep()
	if err == nil || n != 0 || e.orderStatus(o) != domain.OrderPending {
		t.Fatalf("查单失败时不关单，留给下一轮：%d %v", n, err)
	}
	e.pay.QueryErr = nil
	if n, err := e.runOrderSweep(); err != nil || n != 0 {
		t.Fatalf("失败的订单退避，一分钟内不再取：%d %v", n, err)
	}
	e.advance(time.Minute)
	if n, err := e.runOrderSweep(); err != nil || n != 1 || e.orderStatus(o) != domain.OrderClosed {
		t.Fatalf("下一轮关单：%d %v", n, err)
	}
}

// 一直核对失败的订单按次数退避、连续失败多次记一条待处理，不再每一轮占着批次挡住后面的订单。
func TestCloseExpiredOrders_PersistentFailureBacksOff(t *testing.T) {
	e := newEnv(t)
	l := e.listing(e.product(topup100()), 100)
	o := e.order(newUser(), l, 1)
	e.pay.QueryErr = errors.New("rejected")
	e.advance(31 * time.Minute)
	rounds := 0
	for range 245 {
		before := e.pay.Queries
		_, _ = e.runOrderSweep()
		if e.pay.Queries > before {
			rounds++
		}
		e.advance(time.Minute)
	}
	if rounds != 10 || !slices.Equal(e.issueKinds(), []domain.IssueKind{domain.IssueOrderCheckFailed}) {
		t.Fatalf("按 1、2、4…分钟（最长 1 小时）退避，约 4 小时只查 10 次，第 10 次失败记待处理：%d %v", rounds, e.issueKinds())
	}
	if got, _ := e.svc.Order(t.Context(), o.UserID, o.ID); got.Status != domain.OrderPending || got.CheckAttempts != 10 {
		t.Fatalf("仍在重试：%+v", got)
	}
}

func TestOrder_PollingTriggersSync(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	o := e.order(user, e.listing(e.product(topup100()), 100), 1)
	e.orderStatus(o)
	if len(e.pub.OrderSyncs) != 0 {
		t.Fatal("刚下单不查单，等通知")
	}
	e.advance(11 * time.Second)
	e.orderStatus(o)
	if len(e.pub.OrderSyncs) != 1 {
		t.Fatalf("pending 超过 10 秒时入队查单：%v", e.pub.OrderSyncs)
	}
	if err := e.svc.SyncOrder(t.Context(), o.ID); err != nil || e.orderStatus(o) != domain.OrderPending {
		t.Fatalf("渠道还没支付时什么也不做：%v", err)
	}
	e.pay.Pay(o.Number(), e.paidBy(o, "t1"))
	if err := e.svc.SyncOrder(t.Context(), o.ID); err != nil || e.orderStatus(o) != domain.OrderPaid {
		t.Fatalf("查到已支付就入账：%v", err)
	}
}

// 重试用完时记为 failed，最后的错误作为原因；已经处理完的不改，收件箱里没有的什么也不做。
func TestFailChannelNotification(t *testing.T) {
	e := newEnv(t)
	l := e.listing(e.product(topup100()), 100)
	stuck, done := e.order(newUser(), l, 1), e.order(newUser(), l, 1)
	e.notify("evt-stuck", stuck, e.paidBy(stuck, "t1"))
	e.notify("evt-done", done, e.paidBy(done, "t2"))
	ids := e.pub.ChannelNotifications
	if err := e.svc.HandleChannelNotification(t.Context(), ids[1]); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if err := e.svc.FailChannelNotification(t.Context(), id, "dependency down"); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]*domain.ChannelNotification{}
	for _, n := range e.store.ChannelNotifications() {
		got[n.Notification.NotificationID] = n
	}
	if n := got["evt-stuck"]; n.Status != domain.NotificationFailed || n.Error != "dependency down" || n.ProcessedAt == nil {
		t.Fatalf("pending 的记为 failed：%+v", n)
	}
	if n := got["evt-done"]; n.Status != domain.NotificationDone || n.Error != "" {
		t.Fatalf("处理完的不改：%+v", n)
	}
	if err := e.svc.FailChannelNotification(t.Context(), newUser(), "x"); err != nil {
		t.Fatal("收件箱里没有的什么也不做：", err)
	}
	if err := e.svc.HandleChannelNotification(t.Context(), newUser()); err != nil {
		t.Fatal("收件箱里没有的（已清理）不重试：", err)
	}
}

// brokenCheckout 报"已支付"却不给支付结果，违反 PaymentStatus 的约定。
type brokenCheckout struct{ *domaintest.Checkout }

func (brokenCheckout) QueryPayment(context.Context, domain.PaymentQuery) (domain.PaymentStatus, error) {
	return domain.PaymentStatus{State: domain.PaymentPaid}, nil
}

// 渠道报已支付却没给结果时报错：查单任务不 panic，关单扫描不把它当未支付关掉。
func TestQueryPayment_PaidWithoutResultIsAnError(t *testing.T) {
	e := newEnv(t)
	o := e.order(newUser(), e.listing(e.product(topup100()), 100), 1)
	broken := brokenCheckout{e.pay}
	e.withChannels(domain.NewChannels([]domain.Channel{broken}, []string{"wechatpay"}))
	if err := e.svc.SyncOrder(t.Context(), o.ID); err == nil {
		t.Fatal("查单任务报错")
	}
	e.advance(31 * time.Minute)
	if _, err := e.runOrderSweep(); err == nil || e.orderStatus(o) != domain.OrderPending || len(e.pay.Closed) != 0 {
		t.Fatalf("关单扫描不关：%v %v", err, e.pay.Closed)
	}
}

// 关单后才收到支付成功：照常入账（已收到的钱一定履约）。
func TestNotification_PaysClosedOrder(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	o := e.order(user, e.listing(e.product(topup100()), 100), 1)
	e.advance(31 * time.Minute)
	if _, err := e.runOrderSweep(); err != nil || e.orderStatus(o) != domain.OrderClosed {
		t.Fatalf("先关单：%v", err)
	}
	e.notify("evt-late", o, e.paidBy(o, "t-late"))
	if err := e.drain(); err != nil {
		t.Fatal(err)
	}
	if e.orderStatus(o) != domain.OrderPaid || e.balance(user, "credits").Total != 100 {
		t.Fatal("关单后收到的支付照常入账")
	}
}

// 同一个渠道交易号报到两笔订单上：第二笔不入账，记为 failed 人工处理。
func TestNotification_TxnReportedForTwoOrders(t *testing.T) {
	e := newEnv(t)
	l := e.listing(e.product(topup100()), 100)
	a, b := e.order(newUser(), l, 1), e.order(newUser(), l, 1)
	e.notify("evt-a", a, e.paidBy(a, "t-same"))
	e.notify("evt-b", b, e.paidBy(b, "t-same"))
	if err := e.drain(); err != nil {
		t.Fatal(err)
	}
	if e.orderStatus(a) != domain.OrderPaid || e.orderStatus(b) != domain.OrderPending {
		t.Fatal("只有第一笔入账")
	}
	for _, n := range e.store.ChannelNotifications() {
		if n.Notification.NotificationID == "evt-b" && (n.Status != domain.NotificationFailed || n.Error == "") {
			t.Fatalf("第二笔记为 failed：%+v", n)
		}
	}
}

// 订单所在的渠道已经停用（凭证撤下）：关单扫描只关本地订单，不调渠道，也不挡住扫描。
func TestCloseExpiredOrders_DisabledChannel(t *testing.T) {
	e := newEnv(t)
	o := e.order(newUser(), e.listing(e.product(topup100()), 100), 1)
	e.withChannels(domain.NewChannels([]domain.Channel{e.pay}, nil))
	e.advance(31 * time.Minute)
	if n, err := e.runOrderSweep(); err != nil || n != 1 || e.orderStatus(o) != domain.OrderClosed || len(e.pay.Closed) != 0 {
		t.Fatalf("只关本地订单：%d %v %v", n, err, e.pay.Closed)
	}
}
