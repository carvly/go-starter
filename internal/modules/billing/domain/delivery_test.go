package domain_test

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
)

// xpayEnv 在默认环境上加一个形如小程序虚拟支付的渠道 xpay（要求确认发货、通知渠道退款、ios 最低 1 元）。
func xpayEnv(t *testing.T) (*env, *domaintest.ConfirmingCheckout) {
	e := newEnv(t)
	x := &domaintest.ConfirmingCheckout{Inner: &domaintest.Checkout{ChannelName: "xpay", Now: e.now}, Sandbox: true, MinIOSUnitCents: 100}
	e.withChannels(domain.NewChannels([]domain.Channel{e.pay, x}, []string{"wechatpay", "xpay"}))
	return e, x
}

func (e *env) xpayListing(p *domain.Product, amount int64) *domain.Listing {
	e.t.Helper()
	l := &domain.Listing{
		ProductID: p.ID, Channel: "xpay", ExternalRef: map[string]string{"productId": "item-" + p.Code}, PriceSource: domain.PriceMerchant,
		Status: domain.ListingActive, Prices: []domain.Price{{Currency: "CNY", AmountCents: amount}},
	}
	if err := e.svc.CreateListing(e.t.Context(), l); err != nil {
		e.t.Fatalf("CreateListing: %v", err)
	}
	return l
}

func (e *env) xpayOrder(user string, l *domain.Listing) *domain.Order {
	e.t.Helper()
	o, err := e.svc.CreateOrder(e.t.Context(), user, domain.CreateOrderInput{
		ListingID: l.ID, Quantity: 1, IdempotencyKey: newUser(), Client: webClient, PayerCredential: "code-" + user,
	})
	if err != nil {
		e.t.Fatalf("CreateOrder: %v", err)
	}
	return o
}

func (e *env) stored(o *domain.Order) *domain.Order {
	e.t.Helper()
	got, err := e.svc.Order(e.t.Context(), o.UserID, o.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

// signal 送一条发货推送（NotificationSignal），返回应答体。
func (e *env) signal(x *domaintest.ConfirmingCheckout, o *domain.Order) string {
	e.t.Helper()
	ack, err := e.svc.ReceiveNotification(e.t.Context(), "xpay",
		x.Inner.Notify(domain.Notification{Kind: domain.NotificationSignal, NotificationID: "deliver:" + o.ID, OrderNumber: o.Number()}, true))
	if err != nil {
		e.t.Fatal(err)
	}
	if ack.Status != 200 {
		e.t.Fatalf("推送的应答始终是 HTTP 200：%d", ack.Status)
	}
	return string(ack.Body)
}

func TestListing_ProductRefsRequired(t *testing.T) {
	e, _ := xpayEnv(t)
	p := e.product(topup100())
	l := &domain.Listing{ProductID: p.ID, Channel: "xpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		Prices: []domain.Price{{Currency: "CNY", AmountCents: 100}}}
	if err := e.svc.CreateListing(t.Context(), l); err == nil {
		t.Fatal("渠道声明的商品标识没填，上架项不合法")
	}
	opts := e.svc.ChannelOptions()
	i := slices.IndexFunc(opts, func(o domain.ChannelOption) bool { return o.Name == "xpay" })
	if i < 0 || !slices.Equal(opts[i].RefKeys, []domain.RefKey{{Key: "productId", Title: "道具 ID"}}) || opts[i].MerchantRefund {
		t.Fatalf("后台表单按渠道声明显示商品标识；不能在后台退款：%+v", opts)
	}
}

// 预下单把渠道核对过的付款人和环境写进订单，之后查单用订单上的，不再依赖当时的请求。
func TestCreateOrder_PayerAndSandboxFromChannel(t *testing.T) {
	e, x := xpayEnv(t)
	user := newUser()
	l := e.xpayListing(e.product(topup100()), 600)
	_, err := e.svc.CreateOrder(t.Context(), user, domain.CreateOrderInput{ListingID: l.ID, Quantity: 1, IdempotencyKey: "k1", Client: webClient,
		PayerCredential: "code-someone-else"})
	wantIs(t, err, domain.ErrPayerIdentityRequired)

	o := e.xpayOrder(user, l)
	got := e.stored(o)
	if got.Payer != domaintest.PayerOf(user) || !got.Sandbox {
		t.Fatalf("订单记下付款人和环境：%q %v", got.Payer, got.Sandbox)
	}
	req := x.Inner.Requests[len(x.Inner.Requests)-1]
	if req.ExternalRef["productId"] != "item-topup_credits" || req.Quantity != 1 || req.ListAmountCents != 600 {
		t.Fatalf("预下单带上架项的商品标识、件数和原价：%+v", req)
	}
	if err := e.svc.SyncOrder(t.Context(), o.ID); err != nil {
		t.Fatal(err)
	}
	if q := x.Queries[len(x.Queries)-1]; q.Payer != got.Payer || !q.Sandbox {
		t.Fatalf("查单用订单上的付款人和环境：%+v", q)
	}
}

// ios 场景单价低于渠道下限时不建订单、不占优惠。
func TestCreateOrder_BelowChannelFloor(t *testing.T) {
	e, _ := xpayEnv(t)
	user := newUser()
	l := e.xpayListing(e.product(topup100()), 99)
	_, err := e.svc.CreateOrder(t.Context(), user, domain.CreateOrderInput{ListingID: l.ID, Quantity: 2, IdempotencyKey: "k1",
		Client: webClient, PaymentScene: "ios", PayerCredential: "code-" + user})
	wantIs(t, err, domain.ErrPaymentAmountTooLow)
	if orders, _, _ := e.svc.Orders(t.Context(), user, "", 10); len(orders) != 0 {
		t.Fatalf("没有建订单：%d", len(orders))
	}
	e.xpayOrder(user, l) // 其它场景没有下限
}

// 发货推送：当场查单入账，发放了才应答成功；应答成功即渠道记为已发货，推送路径不调"通知已发货"。确认时刻由补做任务查单
// 核实后记下。
func TestSignal_PaysDeliversAndAcks(t *testing.T) {
	e, x := xpayEnv(t)
	user := newUser()
	o := e.xpayOrder(user, e.xpayListing(e.product(topup100()), 600))
	if body := e.signal(x, o); body != `{"ErrCode":1}` {
		t.Fatalf("还没支付的订单回失败：%s", body)
	}
	x.Inner.Pay(o.Number(), e.paidBy(o, "wx-1"))
	if body := e.signal(x, o); body != `{"ErrCode":0}` {
		t.Fatalf("入账并发放后回成功：%s", body)
	}
	got := e.stored(o)
	if got.Status != domain.OrderPaid || got.Fulfillment != domain.FulfillmentDelivered || got.DeliveryConfirmedAt != nil {
		t.Fatalf("入账、发放；确认时刻要等查单核实：%+v", got)
	}
	if e.balance(user, "credits").Total != 100 || len(e.pub.ChannelNotifications) != 0 {
		t.Fatal("发放一次；信号不进收件箱")
	}
	if dl := x.QueryDeadlines[len(x.QueryDeadlines)-1]; dl <= 0 || dl > 4*time.Second {
		t.Fatalf("信号的处理有 4 秒总时限：%v", dl)
	}
	if body := e.signal(x, o); body != `{"ErrCode":0}` || e.balance(user, "credits").Total != 100 {
		t.Fatal("重推只发放一次")
	}
	x.MarkDelivered(o.Number()) // 渠道按应答记为已发货

	if n, err := e.runDeliverySweep(); err != nil || n != 0 {
		t.Fatalf("入账不到一分钟不补做：%d %v", n, err)
	}
	e.advance(2 * time.Minute)
	if n, err := e.runDeliverySweep(); err != nil || n != 1 {
		t.Fatalf("补做：%d %v", n, err)
	}
	if got = e.stored(o); got.DeliveryConfirmedAt == nil || len(x.Confirmed) != 0 {
		t.Fatalf("渠道已是已发货，只记下时刻，不再调通知已发货：%v %v", got.DeliveryConfirmedAt, x.Confirmed)
	}
	if n, _ := e.runDeliverySweep(); n != 0 {
		t.Fatal("确认过的不再取")
	}
}

// 入账时不满足资格的订单不发放：推送绝不回成功，也不向渠道确认发货；渠道不能退款，记待处理。
func TestSignal_UndeliverableNeverAcks(t *testing.T) {
	e, x := xpayEnv(t)
	user := newUser()
	l := e.xpayListing(e.product(templatesPack()), 600)
	first, second := e.xpayOrder(user, l), e.xpayOrder(user, l)
	for _, o := range []*domain.Order{first, second} {
		x.Inner.Pay(o.Number(), e.paidBy(o, "wx-"+o.ID))
	}
	if body := e.signal(x, first); body != `{"ErrCode":0}` {
		t.Fatal(body)
	}
	if body := e.signal(x, second); body != `{"ErrCode":1}` {
		t.Fatalf("不发放的订单回失败：%s", body)
	}
	if got := e.stored(second); got.Status != domain.OrderPaid || got.Fulfillment != domain.FulfillmentUndeliverable {
		t.Fatalf("钱收了，入账，记为不发放：%+v", got)
	}
	if kinds := e.issueKinds(); !slices.Equal(kinds, []domain.IssueKind{domain.IssueIneligiblePayment, domain.IssueRefundUnavailable}) {
		t.Fatalf("渠道不能退款，记待处理：%v", kinds)
	}
	e.advance(2 * time.Minute)
	if _, err := e.runDeliverySweep(); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(x.Confirmed, second.Number()) || e.stored(second).DeliveryConfirmedAt != nil {
		t.Fatal("不发放的订单绝不向渠道确认发货")
	}
}

// 推送丢失：查单入账后由补做任务向渠道确认发货；确认失败留给下一轮。
func TestDeliverySweep_ConfirmsQueriedPayment(t *testing.T) {
	e, x := xpayEnv(t)
	user := newUser()
	o := e.xpayOrder(user, e.xpayListing(e.product(topup100()), 600))
	x.Inner.Pay(o.Number(), e.paidBy(o, "wx-1"))
	if err := e.svc.SyncOrder(t.Context(), o.ID); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(x.Confirmed, []string{o.Number()}) {
		t.Fatalf("订单同步入账后确认发货：%v", x.Confirmed)
	}

	other := e.xpayOrder(user, e.xpayListing(e.product(addonFor(t)), 800))
	x.Inner.Pay(other.Number(), e.paidBy(other, "wx-2"))
	x.ConfirmErr = errors.New("timeout")
	if err := e.svc.SyncOrder(t.Context(), other.ID); err == nil {
		t.Fatal("确认发货失败返回错误")
	}
	if got := e.stored(other); got.Status != domain.OrderPaid || got.DeliveryConfirmedAt != nil {
		t.Fatalf("入账不受影响，确认留给补做：%+v", got)
	}
	e.advance(2 * time.Minute)
	if _, err := e.runDeliverySweep(); err == nil {
		t.Fatal("仍失败时这一轮报错")
	}
	x.ConfirmErr = nil
	if n, err := e.runDeliverySweep(); err != nil || n != 0 {
		t.Fatalf("失败后退避：%d %v", n, err)
	}
	e.advance(2 * time.Minute)
	if n, err := e.runDeliverySweep(); err != nil || n != 1 || e.stored(other).DeliveryConfirmedAt == nil {
		t.Fatalf("下一轮补上：%d %v", n, err)
	}
}

// addonFor 是不需要会员就能买的消耗型商品（与 topup100 编码不同）。
func addonFor(t *testing.T) domain.Product {
	t.Helper()
	p := topup100()
	p.Code = "topup_credits_2"
	return p
}

// 问询由渠道作答、不处理的事件应答成功，都不进收件箱。
func TestNotification_AnsweredAndIgnored(t *testing.T) {
	e, x := xpayEnv(t)
	for kind, want := range map[domain.NotificationKind]string{domain.NotificationAnswered: "answered", domain.NotificationIgnored: "success"} {
		ack, err := e.svc.ReceiveNotification(t.Context(), "xpay", x.Inner.Notify(domain.Notification{Kind: kind, NotificationID: string(kind)}, true))
		if err != nil || string(ack.Body) != want {
			t.Fatalf("%s：%s %v", kind, ack.Body, err)
		}
	}
	if len(e.pub.ChannelNotifications) != 0 {
		t.Fatal("不进收件箱")
	}
}

func TestVerifyNotificationEndpoint(t *testing.T) {
	e, _ := xpayEnv(t)
	ack, err := e.svc.VerifyNotificationEndpoint(t.Context(), "xpay", domain.RawNotification{Query: url.Values{"signature": {"valid"}, "echostr": {"e1"}}})
	if err != nil || string(ack.Body) != "e1" {
		t.Fatalf("签名对时回写 echostr：%s %v", ack.Body, err)
	}
	if ack, _ = e.svc.VerifyNotificationEndpoint(t.Context(), "xpay", domain.RawNotification{Query: url.Values{"echostr": {"e1"}}}); ack.Status != 403 {
		t.Fatalf("签名不对时 403：%d", ack.Status)
	}
	_, err = e.svc.VerifyNotificationEndpoint(t.Context(), "wechatpay", domain.RawNotification{})
	wantIs(t, err, domain.ErrUnknownChannel)
}

// channelRefund 送一条渠道发起的退款通知并处理收件箱。
func (e *env) channelRefund(x *domaintest.ConfirmingCheckout, id string, o *domain.Order, r domain.ChannelRefund) {
	e.t.Helper()
	before := len(e.pub.ChannelNotifications)
	if _, err := e.svc.ReceiveNotification(e.t.Context(), "xpay",
		x.Inner.Notify(domain.Notification{NotificationID: id, OrderNumber: o.Number(), Refund: &r}, true)); err != nil {
		e.t.Fatal(err)
	}
	for _, nid := range e.pub.ChannelNotifications[before:] {
		if err := e.svc.HandleChannelNotification(e.t.Context(), nid); err != nil {
			e.t.Fatal(err)
		}
	}
}

// 渠道里发起的退款（小程序后台退款、Apple 退款）：按渠道退款单号只记一次，收回权益；对不上的记待处理，不写退款。
func TestChannelRefund_RecordedOnceAndReclaims(t *testing.T) {
	e, x := xpayEnv(t)
	user := newUser()
	o := e.xpayOrder(user, e.xpayListing(e.product(topup100()), 600))
	x.Inner.Pay(o.Number(), e.paidBy(o, "wx-1"))
	if err := e.svc.SyncOrder(t.Context(), o.ID); err != nil {
		t.Fatal(err)
	}

	e.channelRefund(x, "refund:rf-0:fail", o, domain.ChannelRefund{State: domain.ChannelRefundFailed, ChannelRefundID: "rf-0", AmountCents: 600})
	if len(e.store.Refunds()) != 0 || len(e.issueKinds()) != 0 {
		t.Fatal("不成功的渠道退款只记日志")
	}
	e.channelRefund(x, "refund:rf-1:ok", o, domain.ChannelRefund{State: domain.ChannelRefundSucceeded, ChannelRefundID: "rf-1", AmountCents: 700})
	if len(e.store.Refunds()) != 0 || !slices.Equal(e.issueKinds(), []domain.IssueKind{domain.IssueNotificationFailed}) {
		t.Fatalf("超过余额不写退款，记待处理：%v", e.issueKinds())
	}

	ok := domain.ChannelRefund{State: domain.ChannelRefundSucceeded, ChannelRefundID: "rf-2", AmountCents: 600}
	e.channelRefund(x, "refund:rf-2:ok", o, ok)
	rs := e.store.Refunds()
	if len(rs) != 1 || rs[0].Initiator != domain.RefundByChannel || rs[0].Status != domain.RefundSucceeded || rs[0].ChannelRefundID != "rf-2" {
		t.Fatalf("记一笔渠道发起的成功退款：%+v", rs)
	}
	if got := e.stored(o); got.RefundedCents != 600 || e.balance(user, "credits").Total != 0 {
		t.Fatalf("累加已退金额、收回权益：%d %+v", got.RefundedCents, e.balance(user, "credits"))
	}
	e.channelRefund(x, "refund:rf-2:again", o, ok)
	if len(e.store.Refunds()) != 1 || len(e.issueKinds()) != 1 {
		t.Fatal("同一渠道退款单号重放只记一次")
	}
	ok.AmountCents = 500
	e.channelRefund(x, "refund:rf-2:changed", o, ok)
	if len(e.store.Refunds()) != 1 || len(e.issueKinds()) != 2 {
		t.Fatalf("重放的金额对不上记待处理：%v", e.issueKinds())
	}
}

// 不通知渠道退款的渠道：没有我方退款单号的退款通知按原来的规则失败，不记账。
func TestChannelRefund_NotReportedByOtherChannels(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	o := e.buy(user, e.listing(e.product(topup100()), 600), 1)
	r := domain.ChannelRefund{State: domain.ChannelRefundSucceeded, ChannelRefundID: "rf-1", AmountCents: 600}
	if _, err := e.svc.ReceiveNotification(t.Context(), "wechatpay",
		e.pay.Notify(domain.Notification{NotificationID: "n1", OrderNumber: o.Number(), Refund: &r}, true)); err != nil {
		t.Fatal(err)
	}
	if err := e.drain(); err != nil {
		t.Fatal(err)
	}
	if len(e.store.Refunds()) != 0 || e.balance(user, "credits").Total != 100 {
		t.Fatal("不记账、不收回")
	}
}

// 同时能由商户退款、又通知渠道发起的退款的渠道，两种余额口径会冲突，不允许登记。
func TestNewChannels_RefunderCannotReportChannelRefunds(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("应当拒绝")
		}
	}()
	domain.NewChannels([]domain.Channel{&refundingReporter{Checkout: &domaintest.Checkout{ChannelName: "x"}}}, nil)
}

type refundingReporter struct{ *domaintest.Checkout }

func (refundingReporter) ReportsChannelRefunds() {}

// 退款推送比本地入账先到（渠道里已退款的订单查单仍是已支付）：先重试，不定为终态；订单入账后再记账、收回，不会钱退了权益还在。
func TestChannelRefund_BeforeLocalPaymentRetries(t *testing.T) {
	e, x := xpayEnv(t)
	user := newUser()
	o := e.xpayOrder(user, e.xpayListing(e.product(topup100()), 600))
	x.Inner.Pay(o.Number(), e.paidBy(o, "wx-1"))
	r := domain.ChannelRefund{State: domain.ChannelRefundSucceeded, ChannelRefundID: "rf-1", AmountCents: 600}
	if _, err := e.svc.ReceiveNotification(t.Context(), "xpay",
		x.Inner.Notify(domain.Notification{NotificationID: "refund:rf-1:0", OrderNumber: o.Number(), Refund: &r}, true)); err != nil {
		t.Fatal(err)
	}
	id := e.pub.ChannelNotifications[0]
	if err := e.svc.HandleChannelNotification(t.Context(), id); err == nil {
		t.Fatal("订单还没入账：返回错误交给队列重试")
	}
	if len(e.issueKinds()) != 0 || len(e.store.Refunds()) != 0 {
		t.Fatal("不记终态的待处理")
	}
	if err := e.svc.SyncOrder(t.Context(), o.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.HandleChannelNotification(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if got := e.stored(o); got.RefundedCents != 600 || e.balance(user, "credits").Total != 0 {
		t.Fatalf("入账后重试记账并收回：%d %+v", got.RefundedCents, e.balance(user, "credits"))
	}
}

// 预下单期间订单过期：不把参数交给客户端。
func TestCreateOrder_InvocationAfterExpiry(t *testing.T) {
	e, x := xpayEnv(t)
	user := newUser()
	l := e.xpayListing(e.product(topup100()), 600)
	x.BeforeCreate = func() { e.advance(31 * time.Minute) }
	_, err := e.svc.CreateOrder(t.Context(), user, domain.CreateOrderInput{ListingID: l.ID, Quantity: 1, IdempotencyKey: "k1",
		Client: webClient, PayerCredential: "code-" + user})
	wantIs(t, err, domain.ErrOrderExpired)
}

// 信号处理超过时限（渠道查单没有应答）时应答失败，让渠道重推，绝不回成功。
func TestSignal_TimeoutRepliesFailure(t *testing.T) {
	e, x := xpayEnv(t)
	o := e.xpayOrder(newUser(), e.xpayListing(e.product(topup100()), 600))
	x.Inner.Pay(o.Number(), e.paidBy(o, "wx-1"))
	x.QueryBlock = true
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond) // 比 4 秒更早的上游时限同样生效
	defer cancel()
	ack, err := e.svc.ReceiveNotification(ctx, "xpay",
		x.Inner.Notify(domain.Notification{Kind: domain.NotificationSignal, NotificationID: "d1", OrderNumber: o.Number()}, true))
	if err != nil || ack.Status != 200 || string(ack.Body) != `{"ErrCode":1}` {
		t.Fatalf("超时回失败：%d %s %v", ack.Status, ack.Body, err)
	}
	if e.stored(o).Status != domain.OrderPending {
		t.Fatal("没有入账")
	}
}

// 交出的参数在真正写入时至少还能用 1 分钟：要求订单剩下的有效期晚于"开始保存 + 写入时限 5 秒 + 1 分钟"。
func TestCreateOrder_InvocationNeedsUsableWindow(t *testing.T) {
	for _, tc := range []struct {
		left time.Duration
		ok   bool
	}{{64 * time.Second, false}, {66 * time.Second, true}} {
		e, x := xpayEnv(t)
		user := newUser()
		l := e.xpayListing(e.product(topup100()), 600)
		x.BeforeCreate = func() { e.advance(30*time.Minute - tc.left) }
		o, err := e.svc.CreateOrder(t.Context(), user, domain.CreateOrderInput{ListingID: l.ID, Quantity: 1, IdempotencyKey: "k1",
			Client: webClient, PayerCredential: "code-" + user})
		if tc.ok {
			if err != nil || o.ClientPayload == nil {
				t.Fatalf("剩 %s：交出参数：%v", tc.left, err)
			}
			continue
		}
		wantIs(t, err, domain.ErrOrderExpired)
		if orders, _, _ := e.svc.Orders(t.Context(), user, "", 10); len(orders) != 1 || orders[0].ClientPayload != nil {
			t.Fatalf("剩 %s：参数没有保存", tc.left)
		}
	}
}

// 渠道给的参数比订单先过期、剩下不到窗口：不交出，按渠道暂时不可用返回（订单还够，同一个 Key 重试）。
func TestCreateOrder_ShortLivedInvocation(t *testing.T) {
	e := newEnv(t)
	e.pay.InvocationTTL = 30 * time.Second
	e.pay.Now = e.now
	_, err := e.svc.CreateOrder(t.Context(), newUser(), domain.CreateOrderInput{ListingID: e.listing(e.product(topup100()), 100).ID,
		Quantity: 1, IdempotencyKey: "k1", Client: webClient})
	wantIs(t, err, domain.ErrPaymentFailed)
}

// blockingWrite 模拟保存参数时等锁、连接池排队直到时限：记下写入的时限，返回超时。
type blockingWrite struct {
	domain.OrderRepository
	deadline *time.Duration
}

func (w blockingWrite) SetInvocation(ctx context.Context, _ string, _ domain.Invocation, _ time.Time) (bool, error) {
	if d, ok := ctx.Deadline(); ok {
		*w.deadline = time.Until(d)
	}
	return false, context.DeadlineExceeded
}

// 写入被拖住时不会拖过写入时限再按旧的判断写入：超时即失败，不交出参数。
func TestCreateOrder_InvocationWriteIsBounded(t *testing.T) {
	e := newEnv(t)
	var deadline time.Duration
	e.wrap = func(d domain.Deps) domain.Deps {
		d.Orders = blockingWrite{OrderRepository: d.Orders, deadline: &deadline}
		return d
	}
	e.rebuild()
	l := e.listing(e.product(topup100()), 100)
	o, err := e.svc.CreateOrder(t.Context(), newUser(), domain.CreateOrderInput{ListingID: l.ID, Quantity: 1, IdempotencyKey: "k1", Client: webClient})
	if err == nil || o != nil {
		t.Fatalf("超时不交出参数：%v", err)
	}
	if deadline <= 4*time.Second || deadline > 5*time.Second {
		t.Fatalf("即使请求本身没有时限，保存参数也有 5 秒的时限：%v", deadline)
	}
}

// 扫描本身不调渠道：渠道再慢、批次再大，扫描都在自己的时限内把到期订单逐个入队，外部调用在每笔订单自己的任务里。
func TestDeliverySweep_DoesNotCallChannel(t *testing.T) {
	e, x := xpayEnv(t)
	l := e.xpayListing(e.product(topup100()), 600)
	for range 3 {
		user := newUser()
		o := e.xpayOrder(user, l)
		x.Inner.Pay(o.Number(), e.paidBy(o, "wx-"+o.ID))
		if err := e.svc.ConfirmPayment(t.Context(), "xpay", o.ID, e.paidBy(o, "wx-"+o.ID)); err != nil {
			t.Fatal(err)
		}
	}
	e.advance(2 * time.Minute)
	x.QueryBlock = true
	queries := len(x.Queries)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	before := len(e.pub.OrderSyncs)
	if n, err := e.svc.ConfirmDueDeliveries(ctx); err != nil || n != 3 || len(e.pub.OrderSyncs)-before != 3 || len(x.Queries) != queries {
		t.Fatalf("只入队、不查单：%d %v，查单 %d 次", n, err, len(x.Queries)-queries)
	}
	if n, _ := e.svc.ConfirmDueDeliveries(ctx); n != 0 {
		t.Fatal("入队后退避，下一轮不重复取")
	}
}
