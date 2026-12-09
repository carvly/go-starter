package domain_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
)

// cancelEnv 是带一个"每人一次"优惠码 ONCE 的加油包：取消后能不能再用这个码，就是优惠有没有被释放。
func cancelEnv(t *testing.T) (*env, *domain.Listing) {
	e := newEnv(t)
	p := e.product(addon2000())
	e.promotion(domain.Promotion{Name: "首单", Code: "ONCE", ProductIDs: []string{p.ID}, OncePerUser: true,
		Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 20}})
	return e, e.listing(p, 2500)
}

// buyer 是满足加油包购买资格（有会员）的用户。
func (e *env) buyer() string {
	e.t.Helper()
	user := newUser()
	e.buy(user, e.listing(e.product(basicYearCard()), 9800), 1)
	return user
}

func (e *env) cancel(o *domain.Order) *domain.Order {
	e.t.Helper()
	got, err := e.svc.CancelOrder(e.t.Context(), o.UserID, o.ID)
	if err != nil {
		e.t.Fatalf("CancelOrder: %v", err)
	}
	return got
}

// codeReusable 报告这个用户现在能不能用 ONCE 再下一单（下成了就说明旧订单的预占已经释放）。
func (e *env) codeReusable(user string, l *domain.Listing) bool {
	e.t.Helper()
	_, err := e.orderWith(user, l, 1, "ONCE")
	if err != nil && !errors.Is(err, domain.ErrPromotionUsed) {
		e.t.Fatalf("orderWith: %v", err)
	}
	return err == nil
}

// 渠道里待支付、渠道能关单：在渠道关单，本地关单并释放优惠，用户能用新订单再用同一个优惠码。
func TestCancelOrder_ClosesAndReleasesPromotion(t *testing.T) {
	e, l := cancelEnv(t)
	user := e.buyer()
	o, err := e.orderWith(user, l, 1, "ONCE")
	if err != nil {
		t.Fatal(err)
	}
	if e.codeReusable(user, l) {
		t.Fatal("取消前优惠被旧订单占着")
	}
	if got := e.cancel(o); got.Status != domain.OrderClosed {
		t.Fatalf("取消后关闭：%s", got.Status)
	}
	if len(e.pay.Closed) != 1 || e.pay.Closed[0] != o.Number() {
		t.Fatalf("先在渠道关单：%v", e.pay.Closed)
	}
	if !e.codeReusable(user, l) {
		t.Fatal("取消后能再用同一个优惠码")
	}
	if got := e.cancel(o); got.Status != domain.OrderClosed || len(e.pay.Closed) != 1 {
		t.Fatal("再次取消什么也不做")
	}
}

// 支付宝在用户输入密码前查单是"没有这笔订单"，但订单仍能在过期前付款：取消不关单、不释放优惠；之后旧单到账照常入账，
// "每人一次"的优惠只用了一次。
func TestCancelOrder_NotFoundAtChannelKeepsPending(t *testing.T) {
	e, l := cancelEnv(t)
	e.pay.HideUnpaid = true
	user := e.buyer()
	o, err := e.orderWith(user, l, 1, "ONCE")
	if err != nil {
		t.Fatal(err)
	}
	if got := e.cancel(o); got.Status != domain.OrderPending {
		t.Fatalf("无法保证付不了，保持待支付：%s", got.Status)
	}
	if len(e.pay.Closed) != 0 || e.codeReusable(user, l) {
		t.Fatal("不关单、不释放优惠")
	}
	e.pay.Pay(o.Number(), e.paidBy(o, "t-late"))
	if err := e.svc.SyncOrder(t.Context(), o.ID); err != nil {
		t.Fatal(err)
	}
	if e.orderStatus(o) != domain.OrderPaid || e.balance(user, "credits").ByKind[domain.BucketAddon] != 2000 {
		t.Fatal("旧单到账照常入账")
	}
	if e.codeReusable(user, l) {
		t.Fatal("优惠已经核销在旧单上，不能再用")
	}
}

// 查单发现已支付：入账，不关单，返回 paid。
func TestCancelOrder_PaidAtChannel(t *testing.T) {
	e, l := cancelEnv(t)
	user := e.buyer()
	o := e.order(user, l, 1)
	e.pay.Pay(o.Number(), e.paidBy(o, "t-paid"))
	if got := e.cancel(o); got.Status != domain.OrderPaid {
		t.Fatalf("已支付的入账：%s", got.Status)
	}
	if len(e.pay.Closed) != 0 || e.balance(user, "credits").ByKind[domain.BucketAddon] != 2000 {
		t.Fatal("入账且不关单")
	}
}

// 查单发现已支付但金额不符：记待处理，不入账也不关单（订单还没过期，留给人工），返回 pending。
func TestCancelOrder_PaidMismatchKeepsPending(t *testing.T) {
	e, l := cancelEnv(t)
	o := e.order(e.buyer(), l, 1)
	wrong := e.paidBy(o, "t-wrong")
	wrong.AmountCents = 1
	e.pay.Pay(o.Number(), wrong)
	if got := e.cancel(o); got.Status != domain.OrderPending || len(e.pay.Closed) != 0 {
		t.Fatalf("不符的不关（本地和渠道都不关）：%s %v", got.Status, e.pay.Closed)
	}
	if issues := e.store.Issues(); len(issues) != 1 || issues[0].Kind != domain.IssuePaymentMismatch {
		t.Fatalf("记一条待处理：%+v", issues)
	}
}

// 渠道里已经关闭：本地关单并释放优惠。
func TestCancelOrder_ClosedAtChannel(t *testing.T) {
	e, l := cancelEnv(t)
	user := e.buyer()
	o, err := e.orderWith(user, l, 1, "ONCE")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.pay.ClosePayment(t.Context(), domain.PaymentQuery{OrderNumber: o.Number()}); err != nil {
		t.Fatal(err)
	}
	if got := e.cancel(o); got.Status != domain.OrderClosed || !e.codeReusable(user, l) {
		t.Fatalf("已关闭的收尾：%s", got.Status)
	}
}

// closesAnyway 关单报错，但渠道里其实已经关了（关单请求到达了渠道、应答丢了）。
type closesAnyway struct{ *domaintest.Checkout }

func (c closesAnyway) ClosePayment(ctx context.Context, q domain.PaymentQuery) error {
	_ = c.Checkout.ClosePayment(ctx, q)
	return errors.New("close: response lost")
}

// 关单失败后再查一次：已支付的入账，已关闭的收尾，待支付和查单出错的保持待支付。
func TestCancelOrder_CloseFailsThenQueriesAgain(t *testing.T) {
	t.Run("已支付", func(t *testing.T) {
		e, l := cancelEnv(t)
		user := e.buyer()
		o := e.order(user, l, 1)
		e.pay.PayDuringClose = new(e.paidBy(o, "t-during"))
		if got := e.cancel(o); got.Status != domain.OrderPaid {
			t.Fatalf("关单时付了款，入账：%s", got.Status)
		}
	})
	t.Run("已关闭", func(t *testing.T) {
		e, l := cancelEnv(t)
		e.withChannels(domain.NewChannels([]domain.Channel{closesAnyway{e.pay}}, []string{"wechatpay"}))
		user := e.buyer()
		o, err := e.orderWith(user, l, 1, "ONCE")
		if err != nil {
			t.Fatal(err)
		}
		if got := e.cancel(o); got.Status != domain.OrderClosed || !e.codeReusable(user, l) {
			t.Fatalf("再查是已关闭，收尾：%s", got.Status)
		}
	})
	t.Run("待支付", func(t *testing.T) {
		e, l := cancelEnv(t)
		o := e.order(e.buyer(), l, 1)
		e.pay.CloseErr = errors.New("close: unavailable")
		if got := e.cancel(o); got.Status != domain.OrderPending || e.pay.Queries != 2 {
			t.Fatalf("关单失败后再查一次，仍是待支付就不动：%s，查单 %d 次", got.Status, e.pay.Queries)
		}
	})
	t.Run("查单出错", func(t *testing.T) {
		e, l := cancelEnv(t)
		o := e.order(e.buyer(), l, 1)
		e.pay.CloseErr = errors.New("close: unavailable")
		queries := 0
		e.withChannels(domain.NewChannels([]domain.Channel{failSecondQuery{e.pay, &queries}}, []string{"wechatpay"}))
		if got := e.cancel(o); got.Status != domain.OrderPending || queries != 2 {
			t.Fatalf("渠道出错按无法保证处理：%s，查单 %d 次", got.Status, queries)
		}
	})
}

// failSecondQuery 数查单次数：第一次正常，之后失败（多查一次的分支会因此报错）。
type failSecondQuery struct {
	*domaintest.Checkout
	n *int
}

func (c failSecondQuery) QueryPayment(ctx context.Context, q domain.PaymentQuery) (domain.PaymentStatus, error) {
	*c.n++
	if *c.n > 1 {
		return domain.PaymentStatus{}, errors.New("query: timeout")
	}
	return c.Checkout.QueryPayment(ctx, q)
}

// 查单失败：无法确定用户有没有付款，保持待支付，不报错。
func TestCancelOrder_QueryFailsKeepsPending(t *testing.T) {
	e, l := cancelEnv(t)
	o := e.order(e.buyer(), l, 1)
	e.pay.QueryErr = errors.New("timeout")
	if got := e.cancel(o); got.Status != domain.OrderPending || len(e.pay.Closed) != 0 {
		t.Fatalf("查单失败不动：%s", got.Status)
	}
}

// noClose 是不能关单的渠道（只实现 Checkout）。
type noClose struct{ c *domaintest.Checkout }

func (n noClose) Name() string  { return n.c.Name() }
func (n noClose) Title() string { return n.c.Title() }
func (n noClose) ResolveScene(client domain.ClientContext, scene string) (string, string, error) {
	return n.c.ResolveScene(client, scene)
}
func (n noClose) Currencies() []string { return n.c.Currencies() }
func (n noClose) CreatePayment(ctx context.Context, r domain.PaymentRequest) (*domain.Invocation, error) {
	return n.c.CreatePayment(ctx, r)
}
func (n noClose) QueryPayment(ctx context.Context, q domain.PaymentQuery) (domain.PaymentStatus, error) {
	return n.c.QueryPayment(ctx, q)
}

// 渠道不能关单、渠道已停用：无法保证付不了，保持待支付。
func TestCancelOrder_CannotCloseKeepsPending(t *testing.T) {
	t.Run("渠道不能关单", func(t *testing.T) {
		e, l := cancelEnv(t)
		e.withChannels(domain.NewChannels([]domain.Channel{noClose{e.pay}}, []string{"wechatpay"}))
		user := e.buyer()
		o, err := e.orderWith(user, l, 1, "ONCE")
		if err != nil {
			t.Fatal(err)
		}
		if got := e.cancel(o); got.Status != domain.OrderPending || e.codeReusable(user, l) {
			t.Fatalf("保持待支付、不释放优惠：%s", got.Status)
		}
	})
	t.Run("渠道已停用", func(t *testing.T) {
		e, l := cancelEnv(t)
		o := e.order(e.buyer(), l, 1)
		e.withChannels(domain.NewChannels([]domain.Channel{e.pay}, nil))
		if got := e.cancel(o); got.Status != domain.OrderPending {
			t.Fatalf("停用的渠道不动：%s", got.Status)
		}
	})
}

// 预下单失败（还没有调起参数）的订单不按本地快照关单：渠道里没有这笔订单，按无法保证处理，保持待支付、不释放优惠，
// 到期后由关单扫描处理。
func TestCancelOrder_NeverInvokedKeepsPending(t *testing.T) {
	e, l := cancelEnv(t)
	user := e.buyer()
	e.pay.Err = errors.New("timeout")
	_, err := e.svc.CreateOrder(t.Context(), user, domain.CreateOrderInput{ListingID: l.ID, Quantity: 1, IdempotencyKey: "k1", Client: webClient, PromotionCode: "ONCE"})
	wantIs(t, err, domain.ErrPaymentFailed)
	e.pay.Err = nil
	orders, _, err := e.svc.Orders(t.Context(), user, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	var o *domain.Order
	for _, x := range orders {
		if x.ListingID == l.ID {
			o = x
		}
	}
	if got := e.cancel(o); got.Status != domain.OrderPending || e.codeReusable(user, l) {
		t.Fatalf("没有渠道事实就不关：%s", got.Status)
	}
}

// 已过期：与关单扫描相同（渠道里没有这笔订单也关，因为过期后渠道不会再收款）。
func TestCancelOrder_ExpiredClosesLikeSweep(t *testing.T) {
	e, l := cancelEnv(t)
	e.pay.HideUnpaid = true
	user := e.buyer()
	o, err := e.orderWith(user, l, 1, "ONCE")
	if err != nil {
		t.Fatal(err)
	}
	e.advance(31 * time.Minute)
	if got := e.cancel(o); got.Status != domain.OrderClosed || !e.codeReusable(user, l) {
		t.Fatalf("过期的按扫描规则关并释放优惠：%s", got.Status)
	}
}

// failingClose 是本地关单失败的订单仓储（数据库故障）。
type failingClose struct{ domain.OrderRepository }

func (failingClose) MarkClosed(context.Context, string, time.Time) (bool, error) {
	return false, errors.New("db: connection reset")
}

// 本地错误照常报出来，不伪装成"渠道暂时不可用、保持待支付"。
func TestCancelOrder_LocalErrorIsReturned(t *testing.T) {
	e, l := cancelEnv(t)
	o := e.order(e.buyer(), l, 1)
	e.wrap = func(d domain.Deps) domain.Deps { d.Orders = failingClose{d.Orders}; return d }
	e.rebuild()
	_, err := e.svc.CancelOrder(t.Context(), o.UserID, o.ID)
	var channelErr *domain.ChannelCallError
	if err == nil || errors.As(err, &channelErr) {
		t.Fatalf("本地关单失败要报错：%v", err)
	}
}

// 已支付、已关闭的什么也不做；别人的订单按不存在处理。
func TestCancelOrder_OnlyOwnPendingOrders(t *testing.T) {
	e, l := cancelEnv(t)
	user := e.buyer()
	o := e.order(user, l, 1)
	_, err := e.svc.CancelOrder(t.Context(), newUser(), o.ID)
	wantIs(t, err, domain.ErrOrderNotFound)
	e.payOrder(o)
	if got := e.cancel(o); got.Status != domain.OrderPaid || len(e.pay.Closed) != 0 {
		t.Fatalf("已支付的不动：%s", got.Status)
	}
}

// 关单扫描遇到"已支付但金额不符"的过期订单：只查一次、不调渠道关单、不入账、记待处理，本地关单并释放优惠（不再被每一轮
// 扫描取出来查单）。共用对齐函数之后这个分支不能变。
func TestCloseExpiredOrders_PaidMismatchClosesLocally(t *testing.T) {
	e, l := cancelEnv(t)
	user := e.buyer()
	queries := 0
	e.withChannels(domain.NewChannels([]domain.Channel{failSecondQuery{e.pay, &queries}}, []string{"wechatpay"}))
	o, err := e.orderWith(user, l, 1, "ONCE")
	if err != nil {
		t.Fatal(err)
	}
	wrong := e.paidBy(o, "t-wrong")
	wrong.AmountCents = 1
	e.pay.Pay(o.Number(), wrong)
	e.advance(31 * time.Minute)
	if n, err := e.runOrderSweep(); err != nil || n != 1 {
		t.Fatalf("处理一笔：%d %v", n, err)
	}
	if queries != 1 || len(e.pay.Closed) != 0 || e.orderStatus(o) != domain.OrderClosed {
		t.Fatalf("查单 %d 次、渠道关单 %v、状态 %s", queries, e.pay.Closed, e.orderStatus(o))
	}
	if issues := e.store.Issues(); len(issues) != 1 || issues[0].Kind != domain.IssuePaymentMismatch {
		t.Fatalf("记待处理：%+v", issues)
	}
	if !e.codeReusable(user, l) {
		t.Fatal("释放优惠")
	}
}

// cancelDuringPrepay 在渠道预下单的过程中触发一次取消（用户在另一个页面放弃了这笔订单）：before 时在渠道受理之前，
// 否则在渠道受理之后、调起参数写入之前。
type cancelDuringPrepay struct {
	*domaintest.Checkout
	before bool
	cancel func(orderID string)
}

func (c cancelDuringPrepay) CreatePayment(ctx context.Context, req domain.PaymentRequest) (*domain.Invocation, error) {
	if c.before {
		c.cancel(req.OrderID)
		return c.Checkout.CreatePayment(ctx, req)
	}
	inv, err := c.Checkout.CreatePayment(ctx, req)
	c.cancel(req.OrderID)
	return inv, err
}

// 取消与预下单交错（两种顺序都覆盖）：只要调起参数交给了客户端，优惠就没有被释放；优惠被释放时，客户端拿不到参数。
func TestCancelOrder_DuringPrepayKeepsPromotionSafe(t *testing.T) {
	for _, name := range []string{"取消在预下单之前", "取消在预下单之后"} {
		t.Run(name, func(t *testing.T) {
			e, l := cancelEnv(t)
			user := e.buyer()
			before := name == "取消在预下单之前"
			e.withChannels(domain.NewChannels([]domain.Channel{cancelDuringPrepay{e.pay, before, func(id string) {
				if _, err := e.svc.CancelOrder(t.Context(), user, id); err != nil {
					t.Error(err)
				}
			}}}, []string{"wechatpay"}))
			o, err := e.orderWith(user, l, 1, "ONCE")
			if err != nil {
				t.Fatal(err)
			}
			released := e.codeReusable(user, l)
			if o.ClientPayload != nil && released {
				t.Fatalf("交出了调起参数，优惠却被释放：%s", o.Status)
			}
		})
	}
}

// writesPayloadBeforeClose 模拟审核指出的交错：取消读到"还没有调起参数"之后、本地关单之前，并发的下单请求写入了调起参数
// （并会把它交给客户端）。
type writesPayloadBeforeClose struct {
	domain.OrderRepository
	written *bool
}

func (w writesPayloadBeforeClose) MarkClosed(ctx context.Context, id string, at time.Time) (bool, error) {
	ok, err := w.SetInvocation(ctx, id, domain.Invocation{Payload: map[string]any{"prepay_id": "late"}, ExpiresAt: at.Add(time.Hour)}, at)
	if err != nil {
		return false, err
	}
	*w.written = ok
	return w.OrderRepository.MarkClosed(ctx, id, at)
}

// 调起参数交给了客户端、渠道又没有关单时，优惠不能被释放：取消只凭渠道事实关单，不凭"本地还没有参数"的快照。
func TestCancelOrder_PayloadWrittenBeforeLocalClose(t *testing.T) {
	e, l := cancelEnv(t)
	user := e.buyer()
	e.pay.Err = errors.New("timeout") // 预下单失败：订单没有调起参数，渠道里也没有这笔订单
	_, err := e.svc.CreateOrder(t.Context(), user, domain.CreateOrderInput{ListingID: l.ID, Quantity: 1, IdempotencyKey: "k1", Client: webClient, PromotionCode: "ONCE"})
	wantIs(t, err, domain.ErrPaymentFailed)
	e.pay.Err = nil
	orders, _, err := e.svc.Orders(t.Context(), user, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	written := false
	e.wrap = func(d domain.Deps) domain.Deps { d.Orders = writesPayloadBeforeClose{d.Orders, &written}; return d }
	e.rebuild()
	if _, err := e.svc.CancelOrder(t.Context(), user, orders[0].ID); err != nil {
		t.Fatal(err)
	}
	if written && e.codeReusable(user, l) && len(e.pay.Closed) == 0 {
		t.Fatal("参数交给了客户端、渠道没关单，优惠却被释放")
	}
}
