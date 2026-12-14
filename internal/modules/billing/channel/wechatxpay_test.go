package channel

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/oauth"
	"app.local/internal/platform/payment/wechatxpay"
	"app.local/internal/platform/payment/wechatxpay/wechatxpaytest"
	"app.local/internal/platform/wechat/push"
)

// fakeMini 是小程序：code 换出的会话按 sessions 给，不认识的 code 按微信拒绝处理。
type fakeMini struct {
	sessions map[string]oauth.WeChatMiniSession
}

func (fakeMini) AppID() string { return wechatxpaytest.AppID }

func (m fakeMini) Session(_ context.Context, code string) (oauth.WeChatMiniSession, error) {
	if code == "" {
		return oauth.WeChatMiniSession{}, oauth.ErrMissingCredential
	}
	s, ok := m.sessions[code]
	if !ok {
		return oauth.WeChatMiniSession{}, oauth.ErrCodeRejected
	}
	return s, nil
}

func (fakeMini) AccessToken(context.Context) (string, error) { return wechatxpaytest.AccessToken, nil }
func (fakeMini) InvalidateAccessToken(string)                {}

func weChatXPayConfig(base string, sandbox bool) WeChatXPayConfig {
	sb := "false"
	if sandbox {
		sb = "true"
	}
	return WeChatXPayConfig{OfferID: wechatxpaytest.OfferID, AppKey: wechatxpaytest.AppKey, Sandbox: sb,
		PushToken: wechatxpaytest.PushToken, PushAESKey: wechatxpaytest.EncodingAESKey, BaseURL: base}
}

var xpayMini = fakeMini{sessions: map[string]oauth.WeChatMiniSession{
	"code-u1":    {OpenID: "o-u1", SessionKey: "sk-u1"},
	"code-other": {OpenID: "o-other", SessionKey: "sk-other"},
}}

func newWeChatXPay(t *testing.T, sandbox bool) (*wechatxpaytest.Server, *weChatXPay) {
	t.Helper()
	srv := wechatxpaytest.NewServer(t)
	s, err := WeChatXPay{}.Settings(weChatXPayConfig(srv.URL, sandbox))
	if err != nil || !s.Enabled {
		t.Fatalf("Settings = %+v %v", s, err)
	}
	c := s.New(Deps{WeChatMini: xpayMini, WeChatOpenIDs: openIDs{"u1/" + wechatxpaytest.AppID: "o-u1"}}).(*weChatXPay)
	c.now = func() time.Time { return time.Unix(1765000100, 0) }
	return srv, c
}

func TestWeChatXPaySettings(t *testing.T) {
	s, err := WeChatXPay{}.Settings(WeChatXPayConfig{})
	if err != nil || s.Enabled || s.New(Deps{}).Name() != WeChatXPayName {
		t.Fatalf("全部没配时不启用，但照样登记：%+v %v", s, err)
	}
	for name, mutate := range map[string]func(*WeChatXPayConfig){
		"只配了一半":          func(c *WeChatXPayConfig) { c.AppKey = "" },
		"环境不是布尔值":        func(c *WeChatXPayConfig) { c.Sandbox = "maybe" },
		"EncodingAESKey": func(c *WeChatXPayConfig) { c.PushAESKey = "short" },
	} {
		cfg := weChatXPayConfig("", true)
		mutate(&cfg)
		if _, err := (WeChatXPay{}).Settings(cfg); err == nil {
			t.Errorf("%s：应当拒绝启动", name)
		}
	}
	s, err = WeChatXPay{}.Settings(weChatXPayConfig("", true))
	if err != nil || !s.Enabled || s.Redacted["wechatxpay_app_key"] != "******" {
		t.Fatalf("配齐时启用、密钥脱敏：%+v %v", s.Redacted, err)
	}
	defer func() {
		if recover() == nil {
			t.Error("没配小程序时拒绝启动")
		}
	}()
	s.New(Deps{})
}

func TestWeChatXPayResolveScene(t *testing.T) {
	_, live := newWeChatXPay(t, false)
	_, sandbox := newWeChatXPay(t, true)
	if scene, app, err := live.ResolveScene(domain.EnvMiniprogramIOS); err != nil || scene != WeChatXPayIOS || app != wechatxpaytest.AppID {
		t.Fatalf("按系统选场景，应用是小程序 AppID：%s %s %v", scene, app, err)
	}
	if scene, _, err := live.ResolveScene(domain.EnvMiniprogramOther); err != nil || scene != WeChatXPayOther {
		t.Fatalf("其它系统：%s %v", scene, err)
	}
	if scene, _, err := sandbox.ResolveScene(domain.EnvMiniprogramOther); err != nil || scene != WeChatXPayOther {
		t.Fatalf("沙箱的其它系统：%s %v", scene, err)
	}
	if _, _, err := sandbox.ResolveScene(domain.EnvMiniprogramIOS); !errors.Is(err, domain.ErrPaymentSceneUnavailable) {
		t.Errorf("沙箱没有 iOS：%v", err)
	}
	for _, env := range allEnvs {
		if env == domain.EnvMiniprogramIOS || env == domain.EnvMiniprogramOther {
			continue
		}
		if _, _, err := live.ResolveScene(env); !errors.Is(err, domain.ErrPaymentSceneUnavailable) {
			t.Errorf("小程序之外的 %s 不可用：%v", env, err)
		}
	}
	if live.MinUnitAmountCents(WeChatXPayIOS, "CNY") != 100 || live.MinUnitAmountCents(WeChatXPayOther, "CNY") != 0 {
		t.Error("iOS 单价最低 1 元")
	}
}

func xpayRequest(code string) domain.PaymentRequest {
	return domain.PaymentRequest{
		OrderID: "o1", UserID: "u1", PayerCredential: code, OrderNumber: orderNumber, ChannelApp: wechatxpaytest.AppID,
		ExternalRef: map[string]string{WeChatXPayProductRefKey: "item-1"}, Quantity: 2, ListAmountCents: 1200, AmountCents: 1000,
		Currency: "CNY", ExpiresAt: time.Unix(1765001900, 0), Scene: WeChatXPayOther,
	}
}

func TestWeChatXPayCreatePayment(t *testing.T) {
	_, c := newWeChatXPay(t, true)
	for name, code := range map[string]string{"没有 code": "", "微信拒绝": "used", "不是登录用户的小程序账号": "code-other"} {
		if _, err := c.CreatePayment(t.Context(), xpayRequest(code)); !errors.Is(err, domain.ErrPayerIdentityRequired) {
			t.Errorf("%s：%v", name, err)
		}
	}
	inv, err := c.CreatePayment(t.Context(), xpayRequest("code-u1"))
	if err != nil {
		t.Fatal(err)
	}
	if inv.Payer != "o-u1" || !inv.Sandbox || !inv.ExpiresAt.Equal(time.Unix(1765001900, 0)) {
		t.Fatalf("付款人、环境，参数有效期是订单有效期：%+v", inv)
	}
	signData, _ := inv.Payload["signData"].(string)
	var d map[string]any
	if err := json.Unmarshal([]byte(signData), &d); err != nil {
		t.Fatal(err)
	}
	if d["productId"] != "item-1" || d["buyQuantity"] != 2.0 || d["goodsPrice"] != 600.0 || d["activitySellingPrice"] != 500.0 ||
		d["outTradeNo"] != orderNumber || d["attach"] != "o1" || d["env"] != 1.0 || d["offerId"] != wechatxpaytest.OfferID {
		t.Fatalf("signData：%s", signData)
	}
	if inv.Payload["paySig"] != wechatxpay.PaySig(wechatxpaytest.AppKey, "requestVirtualPayment", []byte(signData)) ||
		inv.Payload["signature"] != wechatxpay.UserSignature("sk-u1", []byte(signData)) || inv.Payload["mode"] != "short_series_goods" {
		t.Fatalf("两个签名签同一串 signData：%+v", inv.Payload)
	}
}

func TestWeChatXPayQueryAndConfirm(t *testing.T) {
	srv, c := newWeChatXPay(t, true)
	q := domain.PaymentQuery{OrderNumber: orderNumber, Payer: "o-u1", Sandbox: true}
	if st, err := c.QueryPayment(t.Context(), domain.PaymentQuery{OrderNumber: orderNumber, Sandbox: true}); err != nil ||
		st.State != domain.PaymentNotFound || srv.Queries != 0 {
		t.Fatalf("没有付款人（从没给出调起参数）的订单不查：%+v %v", st, err)
	}
	if _, err := c.QueryPayment(t.Context(), q); err == nil {
		t.Fatal("渠道没有这笔订单时原样报错，不猜")
	}
	if _, err := c.QueryPayment(t.Context(), domain.PaymentQuery{OrderNumber: orderNumber, Payer: "o-u1"}); err == nil {
		t.Fatal("订单的环境与本部署不一致时报错")
	}
	for status, want := range map[int]domain.PaymentState{
		wechatxpay.StatusCreated: domain.PaymentPending, wechatxpay.StatusClosed: domain.PaymentClosed,
		wechatxpay.StatusPaid: domain.PaymentPaid, wechatxpay.StatusProviding: domain.PaymentPaid, wechatxpay.StatusProvided: domain.PaymentPaid,
		wechatxpay.StatusRefundDebited: domain.PaymentPaid, wechatxpay.StatusRefundReceived: domain.PaymentPaid,
		wechatxpay.StatusAdFundRecycled: domain.PaymentPaid, wechatxpay.StatusSplitReverted: domain.PaymentPaid,
	} {
		srv.SetOrder(wechatxpay.Order{OrderID: orderNumber, Status: status, PaidFee: 1000, PaidTime: 1765000050, WxOrderID: "wx-1"})
		st, err := c.QueryPayment(t.Context(), q)
		if err != nil || st.State != want {
			t.Fatalf("状态 %d：%+v %v", status, st, err)
		}
		if want == domain.PaymentPaid && (st.Result.ChannelTxnID != "wx-1" || st.Result.AmountCents != 1000 ||
			st.Result.ChannelApp != wechatxpaytest.AppID || !st.Result.PaidAt.Equal(time.Unix(1765000050, 0))) {
			t.Fatalf("交易号用 wx_order_id、金额用 paid_fee：%+v", st.Result)
		}
	}

	srv.SetOrder(wechatxpay.Order{OrderID: orderNumber, Status: 11})
	if _, err := c.QueryPayment(t.Context(), q); err == nil {
		t.Fatal("不认识的状态报错，不当成待支付")
	}
	for _, status := range []int{wechatxpay.StatusCreated, wechatxpay.StatusProviding, 11} {
		srv.SetOrder(wechatxpay.Order{OrderID: orderNumber, Status: status})
		if err := c.ConfirmDelivery(t.Context(), q); err == nil {
			t.Fatalf("状态 %d：没支付、发货中、不认识的都不算确认", status)
		}
	}
	srv.SetOrder(wechatxpay.Order{OrderID: orderNumber, Status: wechatxpay.StatusRefundReceived})
	if err := c.ConfirmDelivery(t.Context(), q); err != nil || len(srv.Provided) != 0 {
		t.Fatalf("已转入退款的不再等待发货，也不调通知已发货：%v %v", err, srv.Provided)
	}
	srv.SetOrder(wechatxpay.Order{OrderID: orderNumber, Status: wechatxpay.StatusPaid, WxOrderID: "wx-1"})
	for range 2 {
		if err := c.ConfirmDelivery(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(srv.Provided, []string{orderNumber}) {
		t.Fatalf("只在待发货时通知已发货，重复调用安全：%v", srv.Provided)
	}
}

// decryptReply 把加密的应答当作一条推送解开（应答与请求是同一个签名、加密算法），核对回填了请求的 nonce。
func decryptReply(t *testing.T, ack domain.NotificationAck, nonce string) []byte {
	t.Helper()
	if ack.Status != 200 {
		t.Fatalf("应答始终是 HTTP 200：%d", ack.Status)
	}
	var r push.Reply
	if err := json.Unmarshal(ack.Body, &r); err != nil {
		t.Fatalf("应答不是加密的 JSON：%s", ack.Body)
	}
	if r.Nonce != nonce {
		t.Fatalf("回填请求的 nonce：%q", r.Nonce)
	}
	codec, err := push.New(push.Config{AppID: wechatxpaytest.AppID, Token: wechatxpaytest.PushToken, EncodingAESKey: wechatxpaytest.EncodingAESKey})
	if err != nil {
		t.Fatal(err)
	}
	q := url.Values{"encrypt_type": {"aes"}, "msg_signature": {r.MsgSignature}, "timestamp": {strconv.FormatInt(r.TimeStamp, 10)}, "nonce": {r.Nonce}}
	body, _ := json.Marshal(map[string]string{"Encrypt": r.Encrypt})
	plain, err := codec.Decrypt(q, body)
	if err != nil {
		t.Fatalf("应答能被官方算法解开：%v", err)
	}
	return plain
}

func TestWeChatXPayNotifications(t *testing.T) {
	_, c := newWeChatXPay(t, true)
	parse := func(event any) (domain.RawNotification, *domain.Notification, error) {
		q, body := wechatxpaytest.Push(t, event)
		raw := domain.RawNotification{Query: q, Body: body}
		n, err := c.ParseNotification(t.Context(), raw)
		return raw, n, err
	}

	raw, n, err := parse(map[string]any{"Event": wechatxpay.EventGoodsDeliver, "OutTradeNo": orderNumber, "Env": 1, "OpenId": "o-u1"})
	if err != nil || n.Kind != domain.NotificationSignal || n.OrderNumber != orderNumber {
		t.Fatalf("发货推送是信号：%+v %v", n, err)
	}
	for ok, want := range map[bool]int{true: 0, false: 1} {
		var r replyBody
		if err := json.Unmarshal(decryptReply(t, c.Reply(raw, n, ok), "123456"), &r); err != nil || r.ErrCode != want {
			t.Fatalf("ok=%v 加密应答 ErrCode %d：%+v %v", ok, want, r, err)
		}
	}
	if _, _, err := parse(map[string]any{"Event": wechatxpay.EventGoodsDeliver, "OutTradeNo": orderNumber, "Env": 0}); !errors.Is(err, domain.ErrNotificationInvalid) {
		t.Fatalf("推送的环境与本部署不一致时拒绝：%v", err)
	}

	_, n, err = parse(map[string]any{"Event": wechatxpay.EventRefund, "WxRefundId": "wxrf-1", "MchOrderId": orderNumber, "MchRefundId": "",
		"RefundFee": 500, "RetCode": 0, "RefundSuccTimestamp": 1765000200})
	if err != nil || n.Kind != domain.NotificationResult || n.NotificationID != "refund:wxrf-1:0" || n.OrderNumber != orderNumber ||
		n.Refund == nil || n.Refund.State != domain.ChannelRefundSucceeded || n.Refund.ChannelRefundID != "wxrf-1" || n.Refund.AmountCents != 500 ||
		!n.Refund.SucceededAt.Equal(time.Unix(1765000200, 0)) {
		t.Fatalf("退款推送：%+v %v", n, err)
	}
	_, n, _ = parse(map[string]any{"Event": wechatxpay.EventRefund, "WxRefundId": "wxrf-2", "MchOrderId": orderNumber, "RetCode": 3, "RetMsg": "x"})
	if n.Refund.State != domain.ChannelRefundFailed || n.NotificationID != "refund:wxrf-2:3" {
		t.Fatalf("失败的退款推送：%+v", n.Refund)
	}

	raw, n, err = parse(map[string]any{"Event": wechatxpay.EventIOSRefundInquiry, "pay_order_id": "p1"})
	if err != nil || n.Kind != domain.NotificationAnswered {
		t.Fatalf("iOS 退款问询由渠道作答：%+v %v", n, err)
	}
	var answer wechatxpay.IOSRefundAnswer
	if err := json.Unmarshal(decryptReply(t, c.Reply(raw, n, true), "123456"), &answer); err != nil || answer.ResultCode != 0 || answer.Evidence == "" {
		t.Fatalf("建议退款并给出依据：%+v %v", answer, err)
	}

	raw, n, err = parse(map[string]any{"Event": "wxa_privacy_apply", "MsgType": "event"})
	if err != nil || n.Kind != domain.NotificationIgnored || string(c.Reply(raw, n, true).Body) != "success" {
		t.Fatalf("不处理的事件回 success：%+v %v", n, err)
	}

	q, body := wechatxpaytest.Push(t, map[string]any{"Event": wechatxpay.EventGoodsDeliver, "OutTradeNo": orderNumber, "Env": 1})
	q.Set("msg_signature", strings.Repeat("0", 40))
	if _, err := c.ParseNotification(t.Context(), domain.RawNotification{Query: q, Body: body}); !errors.Is(err, domain.ErrNotificationInvalid) {
		t.Fatalf("签名不对时拒绝：%v", err)
	}
}

func TestWeChatXPayVerifyEndpoint(t *testing.T) {
	_, c := newWeChatXPay(t, true)
	parts := []string{wechatxpaytest.PushToken, "1765000000", "n1"}
	slices.Sort(parts)
	sum := sha1.Sum([]byte(strings.Join(parts, "")))
	q := url.Values{"timestamp": {"1765000000"}, "nonce": {"n1"}, "echostr": {"e1"}, "signature": {hex.EncodeToString(sum[:])}}
	ack, err := c.VerifyEndpoint(domain.RawNotification{Query: q})
	if err != nil || string(ack.Body) != "e1" {
		t.Fatalf("签名对时回写 echostr：%s %v", ack.Body, err)
	}
	q.Set("signature", "bad")
	if _, err := c.VerifyEndpoint(domain.RawNotification{Query: q}); !errors.Is(err, domain.ErrNotificationInvalid) {
		t.Fatalf("签名不对：%v", err)
	}
}
