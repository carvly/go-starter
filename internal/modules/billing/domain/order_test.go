package domain_test

import (
	"errors"
	"testing"
	"time"
	"uuid"

	"app.local/internal/modules/billing/domain"
)

func TestOrderNumber_RoundTrip(t *testing.T) {
	for range 100 {
		id := uuid.NewV7().String()
		n := domain.OrderNumber(id)
		if len(n) != 26 {
			t.Fatalf("OrderNumber(%s) = %q, want 26 chars", id, n)
		}
		back, ok := domain.ParseOrderNumber(n)
		if !ok || back != id {
			t.Fatalf("ParseOrderNumber(%s) = %s, %v; want %s", n, back, ok, id)
		}
	}
	if got := domain.OrderNumber("00000000-0000-0000-0000-000000000000"); got != "00000000000000000000000000" {
		t.Errorf("全零 = %s", got)
	}
	if got := domain.OrderNumber("ffffffff-ffff-ffff-ffff-ffffffffffff"); got != "7ZZZZZZZZZZZZZZZZZZZZZZZZZ" {
		t.Errorf("全一 = %s", got)
	}
	if _, ok := domain.ParseOrderNumber("8ZZZZZZZZZZZZZZZZZZZZZZZZZ"); ok {
		t.Error("首位超过 7 时超出 128 位，应当拒绝")
	}
	if back, ok := domain.ParseOrderNumber("7zzzzzzzzzzzzzzzzzzzzzzzzz"); !ok || back != "ffffffff-ffff-ffff-ffff-ffffffffffff" {
		t.Error("解码不区分大小写")
	}
}

func TestCreateOrder_Idempotent(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(topup100()), 100)
	user := newUser()
	in := domain.CreateOrderInput{ListingID: l.ID, Quantity: 50, IdempotencyKey: "key-1", Client: webClient}
	first, err := e.svc.CreateOrder(ctx, user, in)
	if err != nil {
		t.Fatal(err)
	}
	if first.AmountCents != 5000 || first.Currency != "CNY" || first.Status != domain.OrderPending || first.ClientPayload["prepay_id"] == nil {
		t.Fatalf("order = %+v", first)
	}
	if req := e.pay.Requests[0]; req.OrderNumber != first.Number() || req.AmountCents != 5000 {
		t.Errorf("预下单参数 = %+v", req)
	}
	again, err := e.svc.CreateOrder(ctx, user, in)
	if err != nil || again.ID != first.ID {
		t.Fatalf("同一个 Key、同样的参数原样返回：%v %v", again, err)
	}
	if len(e.pay.Requests) != 1 {
		t.Errorf("已经预下单成功的不再预下单：%d", len(e.pay.Requests))
	}
	in.Quantity = 51
	_, err = e.svc.CreateOrder(ctx, user, in)
	wantIs(t, err, domain.ErrIdempotencyKeyReused)
	// 另一个用户用同一个 Key 不冲突。
	in.Quantity = 50
	other, err := e.svc.CreateOrder(ctx, newUser(), in)
	if err != nil || other.ID == first.ID {
		t.Fatalf("Key 按用户隔离：%v %v", other, err)
	}
}

func TestCreateOrder_PaymentFailureRetriesWithSameKey(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(topup100()), 100)
	user := newUser()
	in := domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "key-1", Client: webClient}
	e.pay.Err = errors.New("timeout")
	_, err := e.svc.CreateOrder(ctx, user, in)
	wantIs(t, err, domain.ErrPaymentFailed)
	e.pay.Err = nil
	o, err := e.svc.CreateOrder(ctx, user, in)
	if err != nil || o.ClientPayload == nil {
		t.Fatalf("同一个 Key 重试时再预下单：%v %v", o, err)
	}
	if len(e.pay.Requests) != 2 || e.pay.Requests[0].OrderID != e.pay.Requests[1].OrderID {
		t.Errorf("重试用的是同一笔订单：%+v", e.pay.Requests)
	}
}

func TestCreateOrder_Rejections(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	user := newUser()
	addon := e.listing(e.product(addon2000()), 2500)
	pack := e.listing(e.product(templatesPack()), 1200)
	topup := e.listing(e.product(topup100()), 100)
	key := func() string { return uuid.NewV7().String() }

	_, err := e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: addon.ID, IdempotencyKey: key(), Client: webClient})
	wantIs(t, err, domain.ErrNotEligible)
	_, err = e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: uuid.NewV7().String(), IdempotencyKey: key(), Client: webClient})
	wantIs(t, err, domain.ErrListingUnavailable)
	_, err = e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: pack.ID, Quantity: 2, IdempotencyKey: key(), Client: webClient})
	wantIs(t, err, domain.ErrQuantityInvalid)
	_, err = e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: topup.ID, Quantity: 101, IdempotencyKey: key(), Client: webClient})
	wantIs(t, err, domain.ErrQuantityInvalid)
	_, err = e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: topup.ID, Currency: "USD", IdempotencyKey: key(), Client: webClient})
	wantIs(t, err, domain.ErrCurrencyUnavailable)
	_, err = e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: topup.ID, IdempotencyKey: key(), Client: domain.ClientContext{Platform: "web", Channels: []string{"alipay"}}})
	wantIs(t, err, domain.ErrListingUnavailable)

	e.buy(user, pack, 1)
	_, err = e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: pack.ID, IdempotencyKey: key(), Client: webClient})
	wantIs(t, err, domain.ErrAlreadyOwned)
}

func TestCreateOrder_DisabledChannel(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(topup100())
	l := &domain.Listing{ProductID: p.ID, Channel: "alipay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive, Prices: []domain.Price{{Currency: "CNY", AmountCents: 100}}}
	if err := e.svc.CreateListing(ctx, l); err != nil {
		t.Fatal(err)
	}
	_, err := e.svc.CreateOrder(ctx, newUser(), domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k", Client: domain.ClientContext{Platform: "web", Channels: []string{"alipay"}}})
	wantIs(t, err, domain.ErrChannelUnavailable)
}

func TestConfirmPayment(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(topup100()), 100)
	user := newUser()
	o, err := e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: l.ID, Quantity: 3, IdempotencyKey: "k", Client: webClient})
	if err != nil {
		t.Fatal(err)
	}
	wrong := domain.PaymentResult{ChannelTxnID: "t1", AmountCents: 299, Currency: "CNY", PaidAt: e.clock}
	wantIs(t, e.svc.ConfirmPayment(ctx, "wechatpay", o.ID, wrong), domain.ErrPaymentMismatch)
	wantIs(t, e.svc.ConfirmPayment(ctx, "alipay", o.ID, domain.PaymentResult{ChannelTxnID: "t1", AmountCents: 300, Currency: "CNY", PaidAt: e.clock}), domain.ErrPaymentMismatch)
	if b := e.balance(user, "credits"); b.Total != 0 {
		t.Fatalf("金额不符时不入账：%+v", b)
	}
	ok := domain.PaymentResult{ChannelTxnID: "t1", AmountCents: 300, Currency: "CNY", PaidAt: e.clock}
	for range 2 {
		if err := e.svc.ConfirmPayment(ctx, "wechatpay", o.ID, ok); err != nil {
			t.Fatal(err)
		}
	}
	if b := e.balance(user, "credits"); b.Total != 300 || b.ByKind[domain.BucketTopup] != 300 || b.NextExpiry != nil {
		t.Fatalf("重复确认只入账一次，充值永不过期：%+v", b)
	}
	got, err := e.svc.Order(ctx, user, o.ID)
	if err != nil || got.Status != domain.OrderPaid || got.ChannelTxnID != "t1" {
		t.Fatalf("order = %+v, %v", got, err)
	}
	other := ok
	other.ChannelTxnID = "t2"
	wantIs(t, e.svc.ConfirmPayment(ctx, "wechatpay", o.ID, other), domain.ErrPaidByAnotherTransaction)
	if _, err := e.svc.Order(ctx, newUser(), o.ID); !errors.Is(err, domain.ErrOrderNotFound) {
		t.Errorf("别人的订单按不存在处理：%v", err)
	}
}

func TestOrders_Pagination(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(topup100()), 100)
	user := newUser()
	for range 5 {
		e.buy(user, l, 1)
		e.advance(1)
	}
	page1, next, err := e.svc.Orders(ctx, user, "", 2)
	if err != nil || len(page1) != 2 || next == "" {
		t.Fatalf("page1 = %d %q %v", len(page1), next, err)
	}
	page2, next, err := e.svc.Orders(ctx, user, next, 2)
	if err != nil || len(page2) != 2 || next == "" || page2[0].ID == page1[1].ID {
		t.Fatalf("page2 = %d %q %v", len(page2), next, err)
	}
	page3, next, err := e.svc.Orders(ctx, user, next, 2)
	if err != nil || len(page3) != 1 || next != "" {
		t.Fatalf("page3 = %d %q %v", len(page3), next, err)
	}
	_, _, err = e.svc.Orders(ctx, user, "bogus!", 2)
	wantIs(t, err, domain.ErrInvalidCursor)
}

// 支付场景在建订单之前解析：不支持时直接返回，不留下 pending 订单。缺付款人身份原样返回给客户端，不当作渠道暂时不可用；
// 场景和客户端 IP 传给渠道。
func TestCreateOrder_ChannelRejectsRequest(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(topup100()), 100)
	user := newUser()
	_, err := e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k0", Client: webClient, PaymentScene: "unsupported"})
	wantIs(t, err, domain.ErrPaymentSceneUnavailable)
	if orders, _, _ := e.svc.Orders(ctx, user, "", 10); len(orders) != 0 || len(e.pay.Requests) != 0 {
		t.Fatalf("场景不支持时不建订单：%d", len(orders))
	}
	e.pay.Err = domain.ErrPayerIdentityRequired
	_, err = e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k1", Client: webClient, PaymentScene: "jsapi", ClientIP: "203.0.113.7"})
	wantIs(t, err, domain.ErrPayerIdentityRequired)
	if req := e.pay.Requests[0]; req.Scene != "jsapi" || req.ClientIP != "203.0.113.7" || req.UserID != user {
		t.Errorf("预下单参数 = %+v", req)
	}
}

// 解析后的支付场景存在订单上并参与幂等比较：同一个 Key 换了场景不会拿到另一个场景的调起参数。
func TestCreateOrder_SceneIsPartOfIdempotency(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(topup100()), 100)
	user := newUser()
	in := domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k1", Client: webClient, PaymentScene: "native"}
	first, err := e.svc.CreateOrder(ctx, user, in)
	if err != nil || first.PaymentScene != "native" {
		t.Fatalf("场景存在订单上：%+v %v", first, err)
	}
	for _, scene := range []string{"jsapi", ""} {
		in.PaymentScene = scene
		_, err := e.svc.CreateOrder(ctx, user, in)
		wantIs(t, err, domain.ErrIdempotencyKeyReused)
	}
	in.PaymentScene = "native"
	again, err := e.svc.CreateOrder(ctx, user, in)
	if err != nil || again.ID != first.ID || len(e.pay.Requests) != 1 {
		t.Fatalf("同样的场景原样返回：%v %v", again, err)
	}
}

// 场景解析出错时原样返回，不报成 idempotency_key_reused：运维删掉了场景配置，待支付订单用原 Key 重试看到的是
// payment_scene_unavailable；已支付的订单没有东西要付，原样返回。
func TestCreateOrder_ReplayWhenSceneRemoved(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(topup100()), 100)
	user := newUser()
	pending := domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k1", Client: webClient, PaymentScene: "h5"}
	paid := domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k2", Client: webClient, PaymentScene: "h5"}
	if _, err := e.svc.CreateOrder(ctx, user, pending); err != nil {
		t.Fatal(err)
	}
	o, err := e.svc.CreateOrder(ctx, user, paid)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ConfirmPayment(ctx, "wechatpay", o.ID, domain.PaymentResult{ChannelTxnID: "t1", AmountCents: 100, Currency: "CNY", PaidAt: e.clock}); err != nil {
		t.Fatal(err)
	}
	e.pay.Unavailable = []string{"h5"}
	_, err = e.svc.CreateOrder(ctx, user, pending)
	wantIs(t, err, domain.ErrPaymentSceneUnavailable)
	if got, err := e.svc.CreateOrder(ctx, user, paid); err != nil || got.ID != o.ID || got.Status != domain.OrderPaid {
		t.Fatalf("已支付的订单原样返回：%v %v", got, err)
	}
	// 换了一个还支持的场景仍然是参数不同。
	paid.PaymentScene = "native"
	_, err = e.svc.CreateOrder(ctx, user, paid)
	wantIs(t, err, domain.ErrIdempotencyKeyReused)
}

// 调起参数比订单先过期：对客户端不再返回；同一个 Key 重试时按订单上的场景重新预下单。
func TestCreateOrder_RefreshesExpiredInvocation(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.pay.InvocationTTL, e.pay.Now = 5*time.Minute, e.now
	l := e.listing(e.product(topup100()), 100)
	user := newUser()
	in := domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k1", Client: webClient, PaymentScene: "h5", ClientIP: "203.0.113.7"}
	first, err := e.svc.CreateOrder(ctx, user, in)
	if err != nil || first.ClientPayloadExpiresAt == nil || !first.ClientPayloadExpiresAt.Equal(e.clock.Add(5*time.Minute)) {
		t.Fatalf("存下调起参数的有效期：%+v %v", first, err)
	}
	e.advance(6 * time.Minute)
	got, err := e.svc.Order(ctx, user, first.ID)
	if err != nil || got.ClientPayload != nil {
		t.Fatalf("过期的调起参数不返回：%v %v", got.ClientPayload, err)
	}
	again, err := e.svc.CreateOrder(ctx, user, in)
	if err != nil || again.ID != first.ID || len(e.pay.Requests) != 2 || e.pay.Requests[1].Scene != "h5" ||
		again.ClientPayload["prepay_id"] == first.ClientPayload["prepay_id"] {
		t.Fatalf("重新预下单：%+v %v", again, err)
	}
	if got, _ := e.svc.Order(ctx, user, first.ID); got.ClientPayload == nil {
		t.Fatal("新的调起参数照常返回")
	}
}

// 订单过期或渠道不再接受这个订单时返回 order_expired，客户端换一个 Key 重新下单，不会用同一个 Key 一直重试。
func TestCreateOrder_ExpiredOrder(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(topup100()), 100)
	user := newUser()
	in := domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k1", Client: webClient}
	if _, err := e.svc.CreateOrder(ctx, user, in); err != nil {
		t.Fatal(err)
	}
	e.advance(31 * time.Minute)
	_, err := e.svc.CreateOrder(ctx, user, in)
	wantIs(t, err, domain.ErrOrderExpired)

	e.pay.Err = domain.ErrPaymentWindowClosed
	_, err = e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k2", Client: webClient})
	wantIs(t, err, domain.ErrOrderExpired)
}

// 解析场景时渠道给出的应用记在订单上；入账时渠道确认的应用和订单上的不一致按金额不符处理（不入账、告警）。
func TestConfirmPayment_ChecksChannelApp(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(topup100()), 100)
	o, err := e.svc.CreateOrder(ctx, newUser(), domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k", Client: webClient, PaymentScene: "h5"})
	if err != nil || o.ChannelApp != "app-h5" || e.pay.Requests[0].ChannelApp != "app-h5" {
		t.Fatalf("订单记下应用：%+v %v", o, err)
	}
	r := domain.PaymentResult{ChannelApp: "app-other", ChannelTxnID: "t1", AmountCents: 100, Currency: "CNY", PaidAt: e.clock}
	wantIs(t, e.svc.ConfirmPayment(ctx, "wechatpay", o.ID, r), domain.ErrPaymentMismatch)
	r.ChannelApp = "app-h5"
	if err := e.svc.ConfirmPayment(ctx, "wechatpay", o.ID, r); err != nil {
		t.Fatal(err)
	}
}
