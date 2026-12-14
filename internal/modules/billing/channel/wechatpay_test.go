package channel

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
	"app.local/internal/platform/payment/wechatpay/wechatpaytest"
)

type openIDs map[string]string

func (o openIDs) WeChatOpenID(_ context.Context, userID, appid string) (string, error) {
	return o[userID+"/"+appid], nil
}

func weChatPayConfig(base string) WeChatPayConfig {
	return WeChatPayConfig{
		MchID: wechatpaytest.MchID, APIv3Key: wechatpaytest.APIv3Key,
		PrivateKey: wechatpaytest.PrivateKey(), CertSerial: wechatpaytest.CertSerial,
		PublicKeyID: wechatpaytest.PublicKeyID, PublicKey: wechatpaytest.PublicKey(),
		AppIDs:    map[string]string{"native": "wxweb", "h5": "wxweb", "jsapi": "wxmp", "app": "wxapp"},
		NotifyURL: "https://api.example.com/v1/billing/notify/wechatpay", BaseURL: base,
	}
}

func newWeChatPay(t *testing.T) (*wechatpaytest.Server, *weChatPay) {
	t.Helper()
	srv := wechatpaytest.NewServer(t)
	s, err := WeChatPay{}.Settings(weChatPayConfig(srv.URL))
	if err != nil || !s.Enabled {
		t.Fatalf("Settings = %+v %v", s, err)
	}
	return srv, s.New(Deps{WeChatOpenIDs: openIDs{"u1/wxmp": "o-mp"}}).(*weChatPay)
}

const orderNumber = "01KB2Y5V7A0000000000000000"

// paymentRequest 是订单上记了场景和 appid 之后的预下单请求（appid 取 weChatPayConfig 里这个场景的）。
func paymentRequest(scene string) domain.PaymentRequest {
	return domain.PaymentRequest{
		OrderID: "o1", UserID: "u1", OrderNumber: orderNumber, Title: "Pro 会员卡", AmountCents: 5800, Currency: "CNY",
		ExpiresAt: time.Now().Add(30 * time.Minute), Client: domain.ClientContext{Platform: "web"}, Scene: scene,
		ChannelApp: weChatPayConfig("").AppIDs[scene], ClientIP: "203.0.113.7",
	}
}

func TestWeChatPaySettings(t *testing.T) {
	s, err := WeChatPay{}.Settings(WeChatPayConfig{})
	if err != nil || s.Enabled || s.New(Deps{}).Name() != "wechatpay" {
		t.Fatalf("全部没配时不启用，但照样登记：%+v %v", s, err)
	}
	for name, mutate := range map[string]func(*WeChatPayConfig){
		"只配了一半":      func(c *WeChatPayConfig) { c.PrivateKey = "" },
		"APIv3 密钥长度": func(c *WeChatPayConfig) { c.APIv3Key = "short" },
		"私钥格式":       func(c *WeChatPayConfig) { c.PrivateKey = "bad" },
		"没有场景":       func(c *WeChatPayConfig) { c.AppIDs = nil },
		"未知场景":       func(c *WeChatPayConfig) { c.AppIDs = map[string]string{"mini": "wx1"} },
		"通知地址":       func(c *WeChatPayConfig) { c.NotifyURL = "http://api.example.com/notify" },
	} {
		cfg := weChatPayConfig("")
		mutate(&cfg)
		if _, err := (WeChatPay{}).Settings(cfg); err == nil {
			t.Errorf("%s：应当拒绝启动", name)
		}
	}
	s, err = WeChatPay{}.Settings(weChatPayConfig(""))
	if err != nil || !s.Enabled || s.Redacted["wechatpay_private_key"] != "******" || s.Redacted["wechatpay_api_v3_key"] != "******" ||
		s.Redacted["wechatpay_public_key"] != wechatpaytest.PublicKey() {
		t.Fatalf("配齐时启用，密钥脱敏：%+v %v", s.Redacted, err)
	}
	full := weChatPayConfig("https://api2.mch.weixin.qq.com")
	for _, e := range weChatPayEnv {
		if _, ok := s.Redacted[strings.ToLower(e.name)]; !ok {
			t.Errorf("%s 没进启动日志的配置快照", e.name)
		}
		// 只配这一项：不能被当成"全部没配"而悄悄不启用。
		var only WeChatPayConfig
		v, _ := envValue(e.field(&full))
		switch dst := e.field(&only).(type) {
		case *string:
			*dst = v.(string)
		case *map[string]string:
			*dst = v.(map[string]string)
		}
		if _, err := (WeChatPay{}).Settings(only); err == nil {
			t.Errorf("只配了 %s 应当拒绝启动", e.name)
		}
	}
}

// 每个支付环境用的场景：H5 只在微信外的手机浏览器，微信内用 JSAPI，PC 微信按电脑扫码，小程序和 iOS App 不可用。
func TestWeChatPayResolveScene(t *testing.T) {
	_, c := newWeChatPay(t)
	want := map[domain.PaymentEnv][2]string{
		domain.EnvDesktopWeb:       {"native", "wxweb"},
		domain.EnvWeChatDesktopWeb: {"native", "wxweb"},
		domain.EnvMobileWeb:        {"h5", "wxweb"},
		domain.EnvWeChatMobileWeb:  {"jsapi", "wxmp"},
		domain.EnvAndroidApp:       {"app", "wxapp"},
		domain.EnvHarmonyOSApp:     {"app", "wxapp"},
	}
	for _, env := range allEnvs {
		scene, app, err := c.ResolveScene(env)
		w, ok := want[env]
		if ok && (err != nil || scene != w[0] || app != w[1]) || !ok && !errors.Is(err, domain.ErrPaymentSceneUnavailable) {
			t.Errorf("ResolveScene(%s) = %q %q %v, want %v", env, scene, app, err, w)
		}
	}
	cfg := weChatPayConfig("")
	delete(cfg.AppIDs, "native")
	s, err := WeChatPay{}.Settings(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.New(Deps{}).(*weChatPay).ResolveScene(domain.EnvDesktopWeb); !errors.Is(err, domain.ErrPaymentSceneUnavailable) {
		t.Errorf("场景没有配置 appid 时不可用：%v", err)
	}
}

// allEnvs 是全部支付环境，渠道映射的测试逐个核对。
var allEnvs = []domain.PaymentEnv{
	domain.EnvDesktopWeb, domain.EnvMobileWeb, domain.EnvWeChatMobileWeb, domain.EnvWeChatDesktopWeb, domain.EnvMiniprogramWebView,
	domain.EnvAndroidApp, domain.EnvHarmonyOSApp, domain.EnvIOSApp, domain.EnvMiniprogramIOS, domain.EnvMiniprogramOther, "",
}

func TestWeChatPayCreatePayment(t *testing.T) {
	srv, c := newWeChatPay(t)
	ctx := t.Context()
	now := time.Now()
	c.now = func() time.Time { return now }

	native, err := c.CreatePayment(ctx, paymentRequest("native"))
	if err != nil || native.Payload["scene"] != "native" || native.Payload["code_url"] != "weixin://wxpay/bizpayurl/up?pr="+orderNumber ||
		!native.ExpiresAt.Equal(now.Add(2*time.Hour-time.Minute)) {
		t.Fatalf("native：%+v %v", native, err)
	}
	req := srv.Requests[len(srv.Requests)-1]
	if req.Body["appid"] != "wxweb" || req.Body["notify_url"] != "https://api.example.com/v1/billing/notify/wechatpay" ||
		req.Body["description"] != "Pro 会员卡" || req.Body["amount"].(map[string]any)["total"] != float64(5800) {
		t.Errorf("native 下单参数 = %v", req.Body)
	}

	h5, err := c.CreatePayment(ctx, paymentRequest("h5"))
	if err != nil || h5.Payload["scene"] != "h5" || !strings.HasPrefix(h5.Payload["h5_url"].(string), "https://") ||
		!h5.ExpiresAt.Equal(now.Add(4*time.Minute)) ||
		srv.Requests[len(srv.Requests)-1].Body["scene_info"].(map[string]any)["payer_client_ip"] != "203.0.113.7" {
		t.Fatalf("h5_url 5 分钟有效，扣掉 1 分钟余量：%+v %v", h5, err)
	}

	inv, err := c.CreatePayment(ctx, paymentRequest("jsapi"))
	if err != nil {
		t.Fatal(err)
	}
	jsapi := inv.Payload
	if jsapi["appId"] != "wxmp" || jsapi["package"] != "prepay_id=wx"+orderNumber ||
		!wechatpaytest.VerifyInvokeSign(jsapi["paySign"].(string), "wxmp", jsapi["timeStamp"].(string), jsapi["nonceStr"].(string), jsapi["package"].(string)) {
		t.Fatalf("jsapi：%v", jsapi)
	}
	if srv.Requests[len(srv.Requests)-1].Body["payer"].(map[string]any)["openid"] != "o-mp" {
		t.Errorf("jsapi 用服务号下的 openid")
	}
	noOpenID := paymentRequest("jsapi")
	noOpenID.UserID = "u2"
	if _, err := c.CreatePayment(ctx, noOpenID); !errors.Is(err, domain.ErrPayerIdentityRequired) {
		t.Errorf("没有 openid：%v", err)
	}

	inv, err = c.CreatePayment(ctx, paymentRequest("app"))
	if err != nil {
		t.Fatal(err)
	}
	app := inv.Payload
	if app["scene"] != "app" || app["partnerid"] != wechatpaytest.MchID || app["package"] != "Sign=WXPay" ||
		!wechatpaytest.VerifyInvokeSign(app["sign"].(string), "wxapp", app["timestamp"].(string), app["noncestr"].(string), app["prepayid"].(string)) {
		t.Fatalf("app：%v", app)
	}

	if got := (WeChatPay{}).Currencies(); len(got) != 1 || got[0] != "CNY" {
		t.Errorf("只收人民币：%v", got)
	}
	late := paymentRequest("native")
	late.ExpiresAt = now.Add(59 * time.Second)
	if _, err := c.CreatePayment(ctx, late); !errors.Is(err, domain.ErrPaymentWindowClosed) {
		t.Errorf("离订单过期不到 1 分钟：%v", err)
	}
	srv.RejectPrepay("OUT_TRADE_NO_USED")
	if _, err := c.CreatePayment(ctx, paymentRequest("native")); !errors.Is(err, domain.ErrPaymentWindowClosed) {
		t.Errorf("参数和第一次不一致：%v", err)
	}
	srv.RejectPrepay("")
	long := paymentRequest("native")
	long.Title = strings.Repeat("长", 50)
	if _, err := c.CreatePayment(ctx, long); err != nil {
		t.Fatal(err)
	}
	if d := srv.Requests[len(srv.Requests)-1].Body["description"].(string); len(d) != 126 || !strings.HasPrefix(long.Title, d) {
		t.Errorf("描述按字节截断到 127 以内且不截断汉字：%d", len(d))
	}
}

func TestWeChatPayQueryAndClose(t *testing.T) {
	srv, c := newWeChatPay(t)
	ctx := t.Context()
	q := domain.PaymentQuery{OrderNumber: orderNumber}
	state := func() domain.PaymentState {
		t.Helper()
		st, err := c.QueryPayment(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return st.State
	}

	if got := state(); got != domain.PaymentNotFound {
		t.Fatalf("没下过单：%s", got)
	}
	if _, err := c.CreatePayment(ctx, paymentRequest("native")); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != domain.PaymentPending {
		t.Fatalf("NOTPAY：%s", got)
	}
	if err := c.ClosePayment(ctx, q); err != nil || !srv.Closed(orderNumber) {
		t.Fatalf("关单：%v", err)
	}
	if got := state(); got != domain.PaymentClosed {
		t.Fatalf("CLOSED：%s", got)
	}

	paid := "01KB2Y5V7B0000000000000000"
	paidAt := time.Date(2026, 11, 28, 10, 5, 0, 0, time.FixedZone("CST", 8*3600))
	srv.Pay(wechatpaytest.Paid("wxweb", paid, "4200001", 5800, paidAt))
	st, err := c.QueryPayment(ctx, domain.PaymentQuery{OrderNumber: paid})
	if r := st.Result; err != nil || st.State != domain.PaymentPaid || r.ChannelTxnID != "4200001" || r.AmountCents != 5800 ||
		r.Currency != "CNY" || !r.PaidAt.Equal(paidAt) {
		t.Fatalf("已支付：%+v %v", st, err)
	}
}

func TestWeChatPayNotification(t *testing.T) {
	_, c := newWeChatPay(t)
	ctx := t.Context()
	paidAt := time.Now().Truncate(time.Second)
	h, body := wechatpaytest.Notification("EV-1", wechatpaytest.Paid("wxmp", orderNumber, "4200001", 5800, paidAt))
	n, err := c.ParseNotification(ctx, domain.RawNotification{Header: h, Body: body})
	if err != nil || n.NotificationID != "EV-1" || n.OrderNumber != orderNumber || n.Payment == nil ||
		n.Payment.ChannelTxnID != "4200001" || n.Payment.AmountCents != 5800 || !n.Payment.PaidAt.Equal(paidAt) {
		t.Fatalf("支付通知：%+v %v", n, err)
	}
	if _, err := c.ParseNotification(ctx, domain.RawNotification{Header: h, Body: append(body, ' ')}); !errors.Is(err, domain.ErrNotificationInvalid) {
		t.Errorf("请求体被改动：%v", err)
	}
	other := wechatpaytest.Paid("wxmp", orderNumber, "4200001", 5800, paidAt)
	other.MchID = "1900000000"
	h, body = wechatpaytest.Notification("EV-2", other)
	if _, err := c.ParseNotification(ctx, domain.RawNotification{Header: h, Body: body}); !errors.Is(err, domain.ErrNotificationInvalid) {
		t.Errorf("不是本商户的通知：%v", err)
	}
	if a := c.Reply(domain.RawNotification{}, nil, true); a.Status != http.StatusNoContent || len(a.Body) != 0 {
		t.Errorf("接受：%+v", a)
	}
	if a := c.Reply(domain.RawNotification{}, nil, false); a.Status != http.StatusInternalServerError || !strings.Contains(string(a.Body), `"code":"FAIL"`) {
		t.Errorf("失败：%+v", a)
	}
}

// 端到端：domain 的下单、通知、关单扫描接真实的适配层和假的微信支付。
func TestWeChatPay_EndToEnd(t *testing.T) {
	srv, ch := newWeChatPay(t)
	store, pub := domaintest.NewStore(), &domaintest.Publisher{}
	clock := time.Now().Truncate(time.Second)
	store.Now = func() time.Time { return clock }
	d := store.Deps()
	d.Publisher, d.Channels = pub, domain.NewChannels([]domain.Channel{ch}, []string{"wechatpay"})
	d.Config = domain.Config{Location: time.UTC, OrderTTL: 30 * time.Minute, Currency: "CNY"}
	svc := domain.NewService(d)
	domaintest.Define(svc)
	ctx := t.Context()
	p := &domain.Product{Code: "pro_monthly", Kind: domain.ProductMembershipCard, Title: "专业版会员卡", Level: 1, Duration: "P1M", Status: domain.ProductActive}
	if err := svc.CreateProduct(ctx, p); err != nil {
		t.Fatal(err)
	}
	l := &domain.Listing{ProductID: p.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive, AmountCents: 100}
	if err := svc.CreateListing(ctx, l); err != nil {
		t.Fatal(err)
	}
	order := func(key string) *domain.Order {
		o, err := svc.CreateOrder(ctx, "u1", domain.CreateOrderInput{ListingID: l.ID, Quantity: 2, IdempotencyKey: key,
			Client: domain.ClientContext{Platform: "web", OS: "ios", Container: "wechat"}})
		if err != nil {
			t.Fatal(err)
		}
		return o
	}

	paid := order("k1")
	if paid.PaymentScene != "jsapi" || paid.ClientPayload["package"] != "prepay_id=wx"+paid.Number() {
		t.Fatalf("调起参数 = %v", paid.ClientPayload)
	}
	h, body := wechatpaytest.Notification("EV-1", wechatpaytest.Paid("wxmp", paid.Number(), "4200001", 200, clock))
	ack, err := svc.ReceiveNotification(ctx, "wechatpay", domain.RawNotification{Header: h, Body: body})
	if err != nil || ack.Status != http.StatusNoContent {
		t.Fatalf("通知应答 = %+v %v", ack, err)
	}
	if err := svc.HandleChannelNotification(ctx, pub.ChannelNotifications[0]); err != nil {
		t.Fatal(err)
	}
	if o, _ := svc.Order(ctx, "u1", paid.ID); o.Status != domain.OrderPaid || o.ChannelTxnID != "4200001" {
		t.Fatalf("通知入账：%+v", o)
	}

	unpaid := order("k2")
	clock = clock.Add(31 * time.Minute)
	before := len(pub.OrderSyncs)
	if n, err := svc.CloseExpiredOrders(ctx); err != nil || n != 1 {
		t.Fatalf("关单扫描：%d %v", n, err)
	}
	for _, id := range pub.OrderSyncs[before:] { // worker 执行扫描入队的对齐任务
		if err := svc.SyncOrder(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if o, _ := svc.Order(ctx, "u1", unpaid.ID); o.Status != domain.OrderClosed || !srv.Closed(unpaid.Number()) {
		t.Fatalf("过期未付的在微信支付关单后关闭：%+v", o)
	}
}

// appid 已经从配置里删掉，用它下的单的通知照常接受：appid 由订单上记的值核对，不看当前配置。
func TestWeChatPayNotification_RemovedAppID(t *testing.T) {
	_, c := newWeChatPay(t)
	h, body := wechatpaytest.Notification("EV-1", wechatpaytest.Paid("wxold", orderNumber, "4200001", 5800, time.Now()))
	n, err := c.ParseNotification(t.Context(), domain.RawNotification{Header: h, Body: body})
	if err != nil || n.Payment == nil || n.Payment.ChannelApp != "wxold" {
		t.Fatalf("通知照常接受，带上 appid：%+v %v", n, err)
	}
}

const refundNumber = "01KB2Y5V7R0000000000000000"

func weChatPayRefundRequest(number string) domain.RefundRequest {
	return domain.RefundRequest{RefundNumber: number, OrderNumber: orderNumber, ChannelApp: "wxweb", ChannelTxnID: "4200001",
		AmountCents: 1800, TotalCents: 5800, Currency: "CNY", Reason: strings.Repeat("退", 30)}
}

func TestWeChatPayRefund(t *testing.T) {
	srv, c := newWeChatPay(t)
	ctx := t.Context()
	q := domain.RefundQuery{RefundNumber: refundNumber, OrderNumber: orderNumber}
	if r, err := c.QueryRefund(ctx, q); err != nil || r.State != domain.ChannelRefundNotFound {
		t.Fatalf("没申请过：%+v %v", r, err)
	}
	if r, err := c.CreateRefund(ctx, weChatPayRefundRequest(refundNumber)); err != nil || r.State != domain.ChannelRefundFailed {
		t.Fatalf("订单没支付过，微信支付拒绝：%+v %v", r, err)
	}
	srv.Pay(wechatpaytest.Paid("wxweb", orderNumber, "4200001", 5800, time.Now()))

	r, err := c.CreateRefund(ctx, weChatPayRefundRequest(refundNumber))
	if err != nil || r.State != domain.ChannelRefundProcessing || r.ChannelRefundID == "" || r.AmountCents != 1800 || r.SucceededAt != nil {
		t.Fatalf("受理：%+v %v", r, err)
	}
	body := srv.Requests[len(srv.Requests)-1].Body
	reason := body["reason"].(string)
	if body["out_trade_no"] != orderNumber || body["out_refund_no"] != refundNumber ||
		body["notify_url"] != "https://api.example.com/v1/billing/notify/wechatpay" ||
		len(reason) != 78 || !strings.HasPrefix(strings.Repeat("退", 30), reason) {
		t.Errorf("申请参数（退款通知用支付通知的地址，原因截到 80 字节以内）= %v", body)
	}
	if got, err := c.QueryRefund(ctx, q); err != nil || got.State != domain.ChannelRefundProcessing {
		t.Fatalf("处理中：%+v %v", got, err)
	}
	at := time.Date(2026, 11, 28, 10, 5, 0, 0, time.FixedZone("CST", 8*3600))
	srv.SettleRefund(refundNumber, "SUCCESS", at)
	got, err := c.QueryRefund(ctx, q)
	if err != nil || got.State != domain.ChannelRefundSucceeded || got.SucceededAt == nil || !got.SucceededAt.Equal(at) || got.AmountCents != 1800 {
		t.Fatalf("成功：%+v %v", got, err)
	}
	if again, err := c.CreateRefund(ctx, weChatPayRefundRequest(refundNumber)); err != nil || again.State != domain.ChannelRefundSucceeded ||
		srv.Refunds() != 1 {
		t.Fatalf("同一个单号重试只退一次，返回现在的状态：%+v %v", again, err)
	}
	// 重试时微信支付拒绝（如退款单已受理过），以查到的退款单为准，不当成失败。
	srv.RejectRefund("INVALID_REQUEST")
	if again, err := c.CreateRefund(ctx, weChatPayRefundRequest(refundNumber)); err != nil || again.State != domain.ChannelRefundSucceeded {
		t.Fatalf("拒绝但退款单已存在：%+v %v", again, err)
	}
	srv.RejectRefund("NOT_ENOUGH")
	blocked, err := c.CreateRefund(ctx, weChatPayRefundRequest("01KB2Y5V7R0000000000000001"))
	if err != nil || blocked.State != domain.ChannelRefundBlocked || !strings.Contains(blocked.Reason, "NOT_ENOUGH") {
		t.Fatalf("余额不足是暂时退不了，充值后用原单号重试：%+v %v", blocked, err)
	}
	srv.RejectRefund("USER_ACCOUNT_ABNORMAL")
	failed, err := c.CreateRefund(ctx, weChatPayRefundRequest("01KB2Y5V7R0000000000000004"))
	if err != nil || failed.State != domain.ChannelRefundFailed || !strings.Contains(failed.Reason, "USER_ACCOUNT_ABNORMAL") {
		t.Fatalf("明确拒绝：%+v %v", failed, err)
	}
	for _, code := range []string{"SYSTEM_ERROR", "FREQUENCY_LIMITED"} {
		srv.RejectRefund(code)
		if _, err := c.CreateRefund(ctx, weChatPayRefundRequest("01KB2Y5V7R0000000000000002")); err == nil {
			t.Errorf("%s 结果未知，返回 error", code)
		}
	}
	srv.RejectRefund("")

	srv.RefundState("SUCCESS")
	if r, err := c.CreateRefund(ctx, weChatPayRefundRequest("01KB2Y5V7R0000000000000003")); err != nil ||
		r.State != domain.ChannelRefundSucceeded || r.SucceededAt == nil {
		t.Fatalf("受理即成功：%+v %v", r, err)
	}
	srv.RefundState("")
	for state, want := range map[string]domain.ChannelRefundState{"ABNORMAL": domain.ChannelRefundAbnormal, "CLOSED": domain.ChannelRefundFailed} {
		srv.SettleRefund(refundNumber, state, at)
		if got, err := c.QueryRefund(ctx, q); err != nil || got.State != want || got.Reason == "" || got.SucceededAt != nil {
			t.Errorf("%s：%+v %v", state, got, err)
		}
	}
	if _, err := c.CreateRefund(ctx, domain.RefundRequest{RefundNumber: "x", Currency: "USD"}); err == nil {
		t.Error("只退人民币")
	}
}

func TestWeChatPayRefundNotification(t *testing.T) {
	srv, c := newWeChatPay(t)
	ctx := t.Context()
	srv.Pay(wechatpaytest.Paid("wxweb", orderNumber, "4200001", 5800, time.Now()))
	if _, err := c.CreateRefund(ctx, weChatPayRefundRequest(refundNumber)); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Truncate(time.Second)
	h, body := wechatpaytest.RefundNotification("EV-R1", "REFUND.SUCCESS", srv.SettleRefund(refundNumber, "SUCCESS", at))
	n, err := c.ParseNotification(ctx, domain.RawNotification{Header: h, Body: body})
	if err != nil || n.NotificationID != "EV-R1" || n.RefundNumber != refundNumber || n.OrderNumber != orderNumber || n.Payment != nil ||
		n.Refund == nil || n.Refund.State != domain.ChannelRefundSucceeded || n.Refund.AmountCents != 1800 ||
		n.Refund.ChannelRefundID == "" || !n.Refund.SucceededAt.Equal(at) {
		t.Fatalf("退款成功通知：%+v %+v %v", n, n.Refund, err)
	}
	h, body = wechatpaytest.RefundNotification("EV-R2", "REFUND.ABNORMAL", srv.SettleRefund(refundNumber, "ABNORMAL", at))
	if n, err := c.ParseNotification(ctx, domain.RawNotification{Header: h, Body: body}); err != nil || n.Refund == nil ||
		n.Refund.State != domain.ChannelRefundAbnormal {
		t.Errorf("退款异常通知：%+v %v", n, err)
	}
	if _, err := c.ParseNotification(ctx, domain.RawNotification{Header: h, Body: append(body, ' ')}); !errors.Is(err, domain.ErrNotificationInvalid) {
		t.Errorf("请求体被改动：%v", err)
	}
	other := srv.SettleRefund(refundNumber, "SUCCESS", at)
	other.MchID = "1900000000"
	h, body = wechatpaytest.RefundNotification("EV-R3", "REFUND.SUCCESS", other)
	if _, err := c.ParseNotification(ctx, domain.RawNotification{Header: h, Body: body}); !errors.Is(err, domain.ErrNotificationInvalid) {
		t.Errorf("不是本商户的退款通知：%v", err)
	}
}
