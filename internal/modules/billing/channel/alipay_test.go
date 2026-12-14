package channel

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
	"app.local/internal/platform/payment/alipay"
	"app.local/internal/platform/payment/alipay/alipaytest"
)

func alipayConfig(gateway string) AlipayConfig {
	return AlipayConfig{
		AppID: alipaytest.AppID, PrivateKey: alipaytest.PrivateKey(), PublicKey: alipaytest.PublicKey(), SellerID: alipaytest.SellerID,
		Scenes: []string{"page", "wap", "app"}, NotifyURL: "https://api.example.com/v1/billing/notify/alipay",
		ReturnURL: "https://www.example.com/pay/done", Gateway: gateway,
	}
}

func newAlipay(t *testing.T) (*alipaytest.Server, *alipayChannel) {
	t.Helper()
	srv := alipaytest.NewServer(t)
	s, err := Alipay{}.Settings(alipayConfig(srv.URL))
	if err != nil || !s.Enabled {
		t.Fatalf("Settings = %+v %v", s, err)
	}
	return srv, s.New(Deps{}).(*alipayChannel)
}

func alipayRequest(scene string) domain.PaymentRequest {
	return domain.PaymentRequest{
		OrderID: "o1", UserID: "u1", OrderNumber: orderNumber, ChannelApp: alipaytest.AppID, Title: "Pro 会员卡 / 包月", AmountCents: 5800,
		Currency: "CNY", ExpiresAt: time.Now().Add(30 * time.Minute), Client: domain.ClientContext{Platform: "web"}, Scene: scene,
	}
}

func TestAlipaySettings(t *testing.T) {
	s, err := Alipay{}.Settings(AlipayConfig{})
	if err != nil || s.Enabled || s.New(Deps{}).Name() != "alipay" {
		t.Fatalf("全部没配时不启用，但照样登记：%+v %v", s, err)
	}
	for name, mutate := range map[string]func(*AlipayConfig){
		"只配了一半":             func(c *AlipayConfig) { c.PublicKey = "" },
		"私钥格式":              func(c *AlipayConfig) { c.PrivateKey = "bad" },
		"收款商户不是 PID":        func(c *AlipayConfig) { c.SellerID = "123" },
		"没有场景":              func(c *AlipayConfig) { c.Scenes = nil },
		"未知场景":              func(c *AlipayConfig) { c.Scenes = []string{"qr"} },
		"通知地址":              func(c *AlipayConfig) { c.NotifyURL = "http://api.example.com/notify" },
		"网页支付没有 return_url": func(c *AlipayConfig) { c.ReturnURL = "" },
	} {
		cfg := alipayConfig("")
		mutate(&cfg)
		if _, err := (Alipay{}).Settings(cfg); err == nil {
			t.Errorf("%s：应当拒绝启动", name)
		}
	}
	appOnly := alipayConfig("")
	appOnly.Scenes, appOnly.ReturnURL = []string{"app"}, ""
	if s, err := (Alipay{}).Settings(appOnly); err != nil || !s.Enabled {
		t.Errorf("只开 App 支付时不需要 return_url：%v", err)
	}
	s, err = Alipay{}.Settings(alipayConfig("https://openapi.alipay.com/gateway.do"))
	if err != nil || s.Redacted["alipay_private_key"] != "******" || s.Redacted["alipay_public_key"] != alipaytest.PublicKey() {
		t.Fatalf("私钥脱敏：%+v %v", s.Redacted, err)
	}
	full := alipayConfig("https://openapi.alipay.com/gateway.do")
	for _, e := range alipayEnv {
		if _, ok := s.Redacted[strings.ToLower(e.name)]; !ok {
			t.Errorf("%s 没进启动日志的配置快照", e.name)
		}
		var only AlipayConfig
		v, _ := envValue(e.field(&full))
		switch dst := e.field(&only).(type) {
		case *string:
			*dst = v.(string)
		case *[]string:
			*dst = v.([]string)
		}
		if _, err := (Alipay{}).Settings(only); err == nil {
			t.Errorf("只配了 %s 应当拒绝启动", e.name)
		}
	}
}

// 每个支付环境用的场景：微信里（含 PC 微信）付不了支付宝，鸿蒙 App 未核实前不可用；场景要在 ALIPAY_SCENES 里开通。
func TestAlipayResolveScene(t *testing.T) {
	_, c := newAlipay(t)
	want := map[domain.PaymentEnv]string{domain.EnvDesktopWeb: "page", domain.EnvMobileWeb: "wap", domain.EnvAndroidApp: "app"}
	for _, env := range allEnvs {
		scene, app, err := c.ResolveScene(env)
		w, ok := want[env]
		if ok && (err != nil || scene != w || app != alipaytest.AppID) || !ok && !errors.Is(err, domain.ErrPaymentSceneUnavailable) {
			t.Errorf("ResolveScene(%s) = %q %q %v, want %q", env, scene, app, err, w)
		}
	}
	cfg := alipayConfig("")
	cfg.Scenes = []string{"page"}
	s, err := Alipay{}.Settings(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.New(Deps{}).(*alipayChannel).ResolveScene(domain.EnvMobileWeb); !errors.Is(err, domain.ErrPaymentSceneUnavailable) {
		t.Errorf("没有开通的场景不可用：%v", err)
	}
	if got := (Alipay{}).Currencies(); len(got) != 1 || got[0] != "CNY" {
		t.Errorf("只收人民币：%v", got)
	}
}

// payParams 取支付串里的签名参数。
func payParams(t *testing.T, payload map[string]any) url.Values {
	t.Helper()
	raw, _ := payload["order_string"].(string)
	if u, ok := payload["url"].(string); ok {
		parsed, err := url.Parse(u)
		if err != nil {
			t.Fatal(err)
		}
		raw = parsed.RawQuery
	}
	params, err := url.ParseQuery(raw)
	if err != nil || !alipaytest.VerifyParams(params) {
		t.Fatalf("支付串签名验证不过：%v %v", payload, err)
	}
	return params
}

func TestAlipayCreatePayment(t *testing.T) {
	_, c := newAlipay(t)
	ctx := t.Context()
	now := time.Now()
	c.now = func() time.Time { return now }
	for scene, method := range map[string]string{"page": "alipay.trade.page.pay", "wap": "alipay.trade.wap.pay", "app": "alipay.trade.app.pay"} {
		inv, err := c.CreatePayment(ctx, alipayRequest(scene))
		if err != nil || inv.Payload["scene"] != scene || !inv.ExpiresAt.Equal(now.Add(10*time.Minute)) {
			t.Fatalf("%s：%+v %v", scene, inv, err)
		}
		params := payParams(t, inv.Payload)
		if params.Get("method") != method || params.Get("notify_url") != "https://api.example.com/v1/billing/notify/alipay" ||
			!strings.Contains(params.Get("biz_content"), `"subject":"Pro 会员卡   包月"`) || !strings.Contains(params.Get("biz_content"), `"total_amount":"58.00"`) {
			t.Errorf("%s 参数 = %v", scene, params)
		}
		if (scene == "app") != (params.Get("return_url") == "") {
			t.Errorf("%s：只有网页支付带 return_url", scene)
		}
	}
	late := alipayRequest("app")
	late.ExpiresAt = now.Add(4 * time.Minute)
	if _, err := c.CreatePayment(ctx, late); !errors.Is(err, domain.ErrPaymentWindowClosed) {
		t.Errorf("App 支付离过期不到 5 分钟：%v", err)
	}
	late.Scene = "page"
	if _, err := c.CreatePayment(ctx, late); err != nil {
		t.Errorf("网页支付离过期 4 分钟还可以：%v", err)
	}
	// 换了应用 ID 后的老订单：不能用新应用给老订单号重签，按"渠道不再接受这个订单"处理，客户端拿到 order_expired 换 Key。
	other := alipayRequest("page")
	other.ChannelApp = "2021000000000099"
	if _, err := c.CreatePayment(ctx, other); !errors.Is(err, domain.ErrPaymentWindowClosed) {
		t.Errorf("订单上记的应用不是配置的应用：%v", err)
	}
}

func TestAlipayQuery(t *testing.T) {
	srv, c := newAlipay(t)
	ctx := t.Context()
	q := domain.PaymentQuery{OrderNumber: orderNumber}
	state := func() domain.PaymentStatus {
		t.Helper()
		st, err := c.QueryPayment(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := state(); st.State != domain.PaymentNotFound {
		t.Fatalf("还没创单（用户没输密码）：%+v", st)
	}
	srv.Open(orderNumber, 5800)
	if st := state(); st.State != domain.PaymentPending {
		t.Fatalf("等待付款：%+v", st)
	}
	if err := c.ClosePayment(ctx, q); err != nil || state().State != domain.PaymentClosed {
		t.Fatalf("关单：%v", err)
	}
	paidAt := time.Date(2026, 11, 28, 2, 5, 0, 0, time.UTC)
	srv.Pay("01KB2Y5V7B0000000000000000", "2026112822001", 5800, paidAt)
	st, err := c.QueryPayment(ctx, domain.PaymentQuery{OrderNumber: "01KB2Y5V7B0000000000000000"})
	if r := st.Result; err != nil || st.State != domain.PaymentPaid || r.ChannelTxnID != "2026112822001" || r.AmountCents != 5800 ||
		r.Currency != "CNY" || r.ChannelApp != alipaytest.AppID || !r.PaidAt.Equal(paidAt) {
		t.Fatalf("已付款：%+v %v", st, err)
	}
}

func TestAlipayNotification(t *testing.T) {
	_, c := newAlipay(t)
	ctx := t.Context()
	paidAt := time.Now().Truncate(time.Second)
	body := alipaytest.Notification(alipaytest.Paid("notify-1", orderNumber, "2026112822001", 5800, paidAt))
	n, err := c.ParseNotification(ctx, domain.RawNotification{Body: body})
	if err != nil || n.NotificationID != "notify-1:TRADE_SUCCESS" || n.OrderNumber != orderNumber || n.Payment == nil ||
		n.Payment.AmountCents != 5800 || n.Payment.ChannelApp != alipaytest.AppID || !n.Payment.PaidAt.Equal(paidAt) {
		t.Fatalf("付款通知：%+v %v", n, err)
	}
	finished := alipaytest.Paid("notify-2", orderNumber, "2026112822001", 5800, paidAt)
	finished.Set("trade_status", alipay.TradeFinished)
	if n, err := c.ParseNotification(ctx, domain.RawNotification{Body: alipaytest.Notification(finished)}); err != nil || n.Payment == nil {
		t.Errorf("TRADE_FINISHED 也算付款成功：%+v %v", n, err)
	}
	// 去重键带上交易状态：同一个 notify_id 先后来 TRADE_SUCCESS、TRADE_FINISHED 时是两条不同的通知，不依赖"notify_id
	// 是否随状态变化"这个没核实的假设；同一条通知重试时键不变。
	sameID := alipaytest.Paid("notify-1", orderNumber, "2026112822001", 5800, paidAt)
	sameID.Set("trade_status", alipay.TradeFinished)
	again, err := c.ParseNotification(ctx, domain.RawNotification{Body: alipaytest.Notification(sameID)})
	if err != nil || again.NotificationID == n.NotificationID {
		t.Errorf("同一个 notify_id 的不同状态是不同的去重键：%q %q %v", n.NotificationID, again.NotificationID, err)
	}
	retry, _ := c.ParseNotification(ctx, domain.RawNotification{Body: body})
	if retry.NotificationID != n.NotificationID {
		t.Errorf("同一条通知重试时去重键不变：%q %q", retry.NotificationID, n.NotificationID)
	}
	closed := alipaytest.Paid("notify-3", orderNumber, "2026112822001", 5800, paidAt)
	closed.Set("trade_status", alipay.TradeClosed)
	if n, err := c.ParseNotification(ctx, domain.RawNotification{Body: alipaytest.Notification(closed)}); err != nil || n.Payment != nil {
		t.Errorf("TRADE_CLOSED 不带支付结果：%+v %v", n, err)
	}
	if _, err := c.ParseNotification(ctx, domain.RawNotification{Body: append(body, 'x')}); !errors.Is(err, domain.ErrNotificationInvalid) {
		t.Errorf("请求体被改动：%v", err)
	}
	if a := c.Reply(domain.RawNotification{}, nil, true); a.Status != http.StatusOK || string(a.Body) != "success" {
		t.Errorf("接受：%+v", a)
	}
	if a := c.Reply(domain.RawNotification{}, nil, false); string(a.Body) == "success" {
		t.Errorf("失败：%+v", a)
	}
}

// 端到端：domain 的下单、通知、关单扫描接真实的适配层和假的支付宝。
func TestAlipay_EndToEnd(t *testing.T) {
	srv, ch := newAlipay(t)
	store, pub := domaintest.NewStore(), &domaintest.Publisher{}
	clock := time.Now().Truncate(time.Second)
	store.Now = func() time.Time { return clock }
	ch.now = store.Now
	d := store.Deps()
	d.Publisher, d.Channels = pub, domain.NewChannels([]domain.Channel{ch}, []string{"alipay"})
	d.Config = domain.Config{Location: time.UTC, OrderTTL: 30 * time.Minute, Currency: "CNY"}
	svc := domain.NewService(d)
	domaintest.Define(svc)
	ctx := t.Context()
	p := &domain.Product{Code: "pro_monthly", Kind: domain.ProductMembershipCard, Title: "专业版会员卡", Level: 1, Duration: "P1M", Status: domain.ProductActive}
	if err := svc.CreateProduct(ctx, p); err != nil {
		t.Fatal(err)
	}
	l := &domain.Listing{ProductID: p.ID, Channel: "alipay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive, AmountCents: 100}
	if err := svc.CreateListing(ctx, l); err != nil {
		t.Fatal(err)
	}
	order := func(key string) *domain.Order {
		o, err := svc.CreateOrder(ctx, "u1", domain.CreateOrderInput{ListingID: l.ID, Quantity: 2, IdempotencyKey: key,
			Client: domain.ClientContext{Platform: "web", OS: "macos"}})
		if err != nil {
			t.Fatal(err)
		}
		return o
	}

	paid := order("k1")
	if paid.PaymentScene != "page" || paid.ChannelApp != alipaytest.AppID || paid.ClientPayload["url"] == nil {
		t.Fatalf("web 默认电脑网站支付：%+v", paid)
	}
	ack, err := svc.ReceiveNotification(ctx, "alipay", domain.RawNotification{
		Body: alipaytest.Notification(alipaytest.Paid("notify-1", paid.Number(), "2026112822001", 200, clock))})
	if err != nil || string(ack.Body) != "success" {
		t.Fatalf("通知应答 = %+v %v", ack, err)
	}
	if err := svc.HandleChannelNotification(ctx, pub.ChannelNotifications[0]); err != nil {
		t.Fatal(err)
	}
	if o, _ := svc.Order(ctx, "u1", paid.ID); o.Status != domain.OrderPaid || o.ChannelTxnID != "2026112822001" {
		t.Fatalf("通知入账：%+v", o)
	}

	// 用户没打开收银台（支付宝里没有交易）的只关本地；打开了收银台没付的在支付宝关单。
	neverOpened, opened := order("k2"), order("k3")
	srv.Open(opened.Number(), 200)
	clock = clock.Add(31 * time.Minute)
	before := len(pub.OrderSyncs)
	if n, err := svc.CloseExpiredOrders(ctx); err != nil || n != 2 {
		t.Fatalf("关单扫描：%d %v", n, err)
	}
	for _, id := range pub.OrderSyncs[before:] { // worker 执行扫描入队的对齐任务
		if err := svc.SyncOrder(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, o := range []*domain.Order{neverOpened, opened} {
		if got, _ := svc.Order(ctx, "u1", o.ID); got.Status != domain.OrderClosed {
			t.Fatalf("过期未付的关闭：%+v", got)
		}
	}
	if srv.Status(opened.Number()) != alipay.TradeClosed || srv.Status(neverOpened.Number()) != "" {
		t.Fatal("只对支付宝里等待付款的交易调关单")
	}
}

// requestBiz 取假网关收到的请求里的 biz_content。
func requestBiz(t *testing.T, params url.Values) map[string]any {
	t.Helper()
	var b map[string]any
	if err := json.Unmarshal([]byte(params.Get("biz_content")), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func alipayRefundRequest(number string, cents int64) domain.RefundRequest {
	return domain.RefundRequest{RefundNumber: number, OrderNumber: orderNumber, ChannelApp: alipaytest.AppID, ChannelTxnID: "2026112822001",
		AmountCents: cents, TotalCents: 5800, Currency: "CNY", Reason: "用户申请退款"}
}

func TestAlipayRefund(t *testing.T) {
	srv, c := newAlipay(t)
	ctx := t.Context()
	q := domain.RefundQuery{RefundNumber: refundNumber, OrderNumber: orderNumber, ChannelApp: alipaytest.AppID}
	if r, err := c.QueryRefund(ctx, q); err != nil || r.State != domain.ChannelRefundNotFound {
		t.Fatalf("交易不存在：%+v %v", r, err)
	}
	srv.Pay(orderNumber, "2026112822001", 5800, time.Now())
	if r, err := c.QueryRefund(ctx, q); err != nil || r.State != domain.ChannelRefundNotFound {
		t.Fatalf("没退过款（查询成功但没有 refund_status）：%+v %v", r, err)
	}
	r, err := c.CreateRefund(ctx, alipayRefundRequest(refundNumber, 1800))
	if err != nil || r.State != domain.ChannelRefundSucceeded || r.AmountCents != 1800 || r.SucceededAt == nil {
		t.Fatalf("fund_change 为 Y 即成功：%+v %v", r, err)
	}
	if b := requestBiz(t, srv.Requests[len(srv.Requests)-1]); b["out_request_no"] != refundNumber || b["refund_amount"] != "18.00" ||
		b["out_trade_no"] != orderNumber || b["refund_reason"] != "用户申请退款" {
		t.Errorf("退款参数 = %v", b)
	}
	got, err := c.QueryRefund(ctx, q)
	if err != nil || got.State != domain.ChannelRefundSucceeded || got.AmountCents != 1800 || !got.SucceededAt.Equal(*r.SucceededAt) {
		t.Fatalf("查询：%+v %v", got, err)
	}
	if again, err := c.CreateRefund(ctx, alipayRefundRequest(refundNumber, 1800)); err != nil || again.State != domain.ChannelRefundSucceeded ||
		again.AmountCents != 1800 || srv.Refunds(orderNumber) != 1 {
		t.Fatalf("同一个请求号重试（fund_change 为 N）以查询为准，只退一次：%+v %v", again, err)
	}
	srv.RejectRefund("ACQ.SELLER_BALANCE_NOT_ENOUGH")
	blocked, err := c.CreateRefund(ctx, alipayRefundRequest("01KB2Y5V7R0000000000000001", 100))
	if err != nil || blocked.State != domain.ChannelRefundBlocked || !strings.Contains(blocked.Reason, "ACQ.SELLER_BALANCE_NOT_ENOUGH") {
		t.Fatalf("卖家余额不足是暂时退不了，充值后用原请求号重试：%+v %v", blocked, err)
	}
	srv.RejectRefund("ACQ.TRADE_NOT_ALLOW_REFUND")
	failed, err := c.CreateRefund(ctx, alipayRefundRequest("01KB2Y5V7R0000000000000004", 100))
	if err != nil || failed.State != domain.ChannelRefundFailed || !strings.Contains(failed.Reason, "ACQ.TRADE_NOT_ALLOW_REFUND") {
		t.Fatalf("明确拒绝：%+v %v", failed, err)
	}
	// 拒绝了，但这个请求号之前已经退成：以查到的为准。
	if again, err := c.CreateRefund(ctx, alipayRefundRequest(refundNumber, 1800)); err != nil || again.State != domain.ChannelRefundSucceeded {
		t.Fatalf("拒绝但已退成：%+v %v", again, err)
	}
	srv.RejectRefund("ACQ.SYSTEM_ERROR")
	if _, err := c.CreateRefund(ctx, alipayRefundRequest("01KB2Y5V7R0000000000000002", 100)); err == nil {
		t.Error("系统错误结果未知，返回 error")
	}
	srv.RejectRefund("")
	if r, err := c.CreateRefund(ctx, alipayRefundRequest("01KB2Y5V7R0000000000000003", 4001)); err != nil || r.State != domain.ChannelRefundFailed {
		t.Fatalf("累计超过订单金额：%+v %v", r, err)
	}
	if _, err := c.CreateRefund(ctx, domain.RefundRequest{RefundNumber: "x", Currency: "USD"}); err == nil {
		t.Error("只退人民币")
	}
}

func TestAlipayRefundNotification(t *testing.T) {
	_, c := newAlipay(t)
	ctx := t.Context()
	at := time.Now()
	parse := func(f url.Values) *domain.Notification {
		t.Helper()
		n, err := c.ParseNotification(ctx, domain.RawNotification{Body: alipaytest.Notification(f)})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	paid := parse(alipaytest.Paid("notify-1", orderNumber, "2026112822001", 5800, at))
	partial := parse(alipaytest.Refunded("notify-1", orderNumber, "2026112822001", refundNumber, 5800, 1800, at))
	if partial.RefundNumber != refundNumber || partial.Refund != nil || partial.Payment != nil || partial.OrderNumber != orderNumber ||
		partial.NotificationID == paid.NotificationID {
		t.Fatalf("部分退款后的通知（仍是 TRADE_SUCCESS）是退款通知，不是付款，去重键与付款通知不同：%+v", partial)
	}
	full := parse(alipaytest.Refunded("notify-2", orderNumber, "2026112822001", "01KB2Y5V7R0000000000000001", 5800, 5800, at))
	if full.RefundNumber != "01KB2Y5V7R0000000000000001" || full.Refund != nil || full.Payment != nil {
		t.Fatalf("全额退款后的通知：%+v", full)
	}
	tampered := alipaytest.Notification(alipaytest.Refunded("notify-3", orderNumber, "T", refundNumber, 5800, 1800, at))
	if _, err := c.ParseNotification(ctx, domain.RawNotification{Body: append(tampered, 'x')}); !errors.Is(err, domain.ErrNotificationInvalid) {
		t.Errorf("请求体被改动：%v", err)
	}
}
