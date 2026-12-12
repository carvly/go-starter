package wechatpay_test

import (
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"app.local/internal/platform/crypto"
	"app.local/internal/platform/payment/wechatpay"
	"app.local/internal/platform/payment/wechatpay/wechatpaytest"
)

// 凭证和签名都用 wechatpaytest 的（假服务器、渠道适配层的测试共用一套），这里只补固定时钟和能篡改应答的小服务器。
const (
	mchID    = wechatpaytest.MchID
	apiV3Key = wechatpaytest.APIv3Key
)

var now = time.Date(2026, 11, 28, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))

// merchantKey 是商户 API 私钥（wechatpaytest 的，按配置的格式解析，顺带测 ParsePrivateKey）。
func merchantKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := crypto.ParseRSAPrivateKey(wechatpaytest.PrivateKey())
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newClient(t *testing.T, base string) *wechatpay.Client {
	t.Helper()
	pub, err := crypto.ParseRSAPublicKey(wechatpaytest.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	cfg := wechatpay.Config{
		MchID: mchID, APIv3Key: apiV3Key, PrivateKey: merchantKey(t), CertSerial: wechatpaytest.CertSerial,
		PublicKeyID: wechatpaytest.PublicKeyID, PublicKey: pub, BaseURL: base, Now: func() time.Time { return now },
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	c, err := wechatpay.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// server 是假的微信支付：校验请求签名，按 handle 给出应答并签名；tamper 时签名后改动应答体。
type server struct {
	handle  func(r *http.Request, body []byte) (int, string)
	lastReq *http.Request
	lastRaw []byte
	tamper  bool
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.lastReq, s.lastRaw = r, body
	if !wechatpaytest.VerifyRequest(r, body) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"SIGN_ERROR","message":"bad signature"}`))
		return
	}
	status, resp := s.handle(r, body)
	if status < 300 {
		for k, v := range wechatpaytest.SignedHeader(resp, now) {
			w.Header()[k] = v
		}
		if s.tamper {
			resp += " "
		}
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte(resp))
}

func newServer(t *testing.T, handle func(r *http.Request, body []byte) (int, string)) (*server, *wechatpay.Client) {
	t.Helper()
	s := &server{handle: handle}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	return s, newClient(t, ts.URL)
}

func prepay() wechatpay.Prepay {
	return wechatpay.Prepay{
		AppID: "wxapp", Description: "Pro 会员卡", OutTradeNo: "01KB0000000000000000000000",
		TimeExpire: now.Add(30 * time.Minute), NotifyURL: "https://api.example.com/v1/billing/notify/wechatpay", Total: 5800,
		OpenID: "o-user", ClientIP: "203.0.113.7",
	}
}

func TestPrepay(t *testing.T) {
	var got map[string]any
	s, c := newServer(t, func(r *http.Request, body []byte) (int, string) {
		got = nil
		_ = json.Unmarshal(body, &got)
		switch r.URL.Path {
		case "/v3/pay/transactions/native":
			return 200, `{"code_url":"weixin://wxpay/bizpayurl/up?pr=x"}`
		case "/v3/pay/transactions/h5":
			return 200, `{"h5_url":"https://wx.tenpay.com/x"}`
		default:
			return 200, `{"prepay_id":"wx2014"}`
		}
	})
	ctx := t.Context()
	id, err := c.PrepayJSAPI(ctx, prepay())
	if err != nil || id != "wx2014" {
		t.Fatalf("jsapi = %q %v", id, err)
	}
	if s.lastReq.URL.Path != "/v3/pay/transactions/jsapi" || s.lastReq.Header.Get("Content-Type") != "application/json" {
		t.Errorf("request = %s %v", s.lastReq.URL, s.lastReq.Header)
	}
	amount := got["amount"].(map[string]any)
	if got["appid"] != "wxapp" || got["mchid"] != mchID || got["out_trade_no"] != "01KB0000000000000000000000" ||
		got["time_expire"] != "2026-11-28T10:30:00+08:00" || amount["total"] != float64(5800) || amount["currency"] != "CNY" ||
		got["payer"].(map[string]any)["openid"] != "o-user" || got["scene_info"] != nil {
		t.Errorf("jsapi body = %v", got)
	}
	if id, err = c.PrepayApp(ctx, prepay()); err != nil || id != "wx2014" || got["payer"] != nil {
		t.Errorf("app = %q %v %v", id, err, got)
	}
	if u, err := c.PrepayNative(ctx, prepay()); err != nil || !strings.HasPrefix(u, "weixin://") || got["payer"] != nil {
		t.Errorf("native = %q %v", u, err)
	}
	u, err := c.PrepayH5(ctx, prepay())
	scene, _ := got["scene_info"].(map[string]any)
	if err != nil || u != "https://wx.tenpay.com/x" || scene["payer_client_ip"] != "203.0.113.7" ||
		scene["h5_info"].(map[string]any)["type"] != "Wap" || got["payer"] != nil {
		t.Errorf("h5 = %q %v %v", u, err, got)
	}
}

func TestQueryAndClose(t *testing.T) {
	state := "SUCCESS"
	s, c := newServer(t, func(r *http.Request, _ []byte) (int, string) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/close"):
			return 204, ""
		case strings.HasSuffix(r.URL.Path, "/missing"):
			return 404, `{"code":"ORDER_NOT_EXIST","message":"订单不存在"}`
		}
		return 200, `{"appid":"wxapp","mchid":"` + mchID + `","out_trade_no":"N1","transaction_id":"4200","trade_type":"NATIVE",
			"trade_state":"` + state + `","success_time":"2026-11-28T10:05:00+08:00","amount":{"total":5800,"payer_total":5800,"currency":"CNY"}}`
	})
	ctx := t.Context()
	tx, err := c.QueryByOutTradeNo(ctx, "N1")
	if err != nil || !tx.Paid() || tx.TransactionID != "4200" || tx.Amount.Total != 5800 {
		t.Fatalf("query = %+v %v", tx, err)
	}
	if s.lastReq.URL.RequestURI() != "/v3/pay/transactions/out-trade-no/N1?mchid="+mchID || s.lastReq.Method != http.MethodGet || len(s.lastRaw) != 0 {
		t.Errorf("query request = %s %s", s.lastReq.Method, s.lastReq.URL)
	}
	if at, err := tx.PaidAt(); err != nil || !at.Equal(now.Add(5*time.Minute)) {
		t.Errorf("PaidAt = %v %v", at, err)
	}
	state = "NOTPAY"
	if tx, err = c.QueryByOutTradeNo(ctx, "N1"); err != nil || tx.Paid() {
		t.Errorf("NOTPAY 不算支付：%+v %v", tx, err)
	}
	_, err = c.QueryByOutTradeNo(ctx, "missing")
	if !errors.Is(err, wechatpay.ErrOrderNotExist) {
		t.Errorf("订单不存在 = %v", err)
	}
	// 错误码作为出站指标的 error_type，付款前查单的 ORDER_NOT_EXIST 能在告警里排除；前缀只由 httpclient 加一次。
	if apiErr, ok := errors.AsType[*wechatpay.APIError](err); !ok || apiErr.ErrorType() != "ORDER_NOT_EXIST" {
		t.Errorf("ErrorType = %v", err)
	}
	if strings.Count(err.Error(), "wechatpay") != 1 {
		t.Errorf("服务名重复：%v", err)
	}
	if got := (&wechatpay.APIError{Status: 502}).ErrorType(); got != "" {
		t.Errorf("没有错误码时不覆盖状态码：%q", got)
	}
	if err := c.Close(ctx, "N1"); err != nil {
		t.Fatalf("close = %v", err)
	}
	if s.lastReq.URL.Path != "/v3/pay/transactions/out-trade-no/N1/close" || string(s.lastRaw) != `{"mchid":"`+mchID+`"}` {
		t.Errorf("close request = %s %s", s.lastReq.URL, s.lastRaw)
	}
}

func TestResponseVerification(t *testing.T) {
	s, c := newServer(t, func(*http.Request, []byte) (int, string) { return 200, `{"prepay_id":"wx1"}` })
	s.tamper = true
	if _, err := c.PrepayApp(t.Context(), prepay()); !errors.Is(err, wechatpay.ErrSignature) {
		t.Fatalf("应答被改动时验签失败：%v", err)
	}
	s.tamper = false
	s.handle = func(*http.Request, []byte) (int, string) {
		return 400, `{"code":"PARAM_ERROR","message":"bad"}`
	}
	_, err := c.PrepayApp(t.Context(), prepay())
	if apiErr, ok := errors.AsType[*wechatpay.APIError](err); !ok || apiErr.Status != 400 || apiErr.Code != "PARAM_ERROR" {
		t.Fatalf("错误应答 = %v", err)
	}
	if errors.Is(err, wechatpay.ErrOutTradeNoUsed) || errors.Is(err, wechatpay.ErrOrderNotExist) {
		t.Error("没有约定含义的错误码不匹配任何哨兵错误")
	}
	for code, want := range map[string]error{"OUT_TRADE_NO_USED": wechatpay.ErrOutTradeNoUsed, "ORDER_CLOSED": wechatpay.ErrOrderClosed} {
		s.handle = func(*http.Request, []byte) (int, string) { return 403, `{"code":"` + code + `","message":"x"}` }
		if _, err := c.PrepayApp(t.Context(), prepay()); !errors.Is(err, want) {
			t.Errorf("%s 应当匹配 %v：%v", code, want, err)
		}
	}
}

func TestNotification(t *testing.T) {
	c := newClient(t, "")
	paid := wechatpaytest.Paid("wxapp", "N1", "4200", 5800, now)
	paid.Amount.PayerTotal, paid.Payer.OpenID = 5700, "o-user"
	_, raw := wechatpaytest.NotificationAt("EV-2018022511223320873", paid, now)
	body := string(raw)
	n, err := c.ParseNotification(wechatpaytest.SignedHeader(body, now), []byte(body))
	if err != nil || n.ID != "EV-2018022511223320873" || n.EventType != wechatpay.EventTransactionSuccess {
		t.Fatalf("notification = %+v %v", n, err)
	}
	tx, err := c.DecryptTransaction(n)
	if err != nil || tx.OutTradeNo != "N1" || tx.Amount.Total != 5800 || tx.Amount.PayerTotal != 5700 || tx.Payer.OpenID != "o-user" {
		t.Fatalf("transaction = %+v %v", tx, err)
	}

	h := wechatpaytest.SignedHeader(body, now)
	h.Set(wechatpay.HeaderSignature, "WECHATPAY/SIGNTEST/"+h.Get(wechatpay.HeaderSignature))
	for name, header := range map[string]http.Header{
		"签名探测":  h,
		"时间戳过旧": wechatpaytest.SignedHeader(body, now.Add(-6*time.Minute)),
		"不认识的公钥": func() http.Header {
			h := wechatpaytest.SignedHeader(body, now)
			h.Set(wechatpay.HeaderSerial, "PUB_KEY_ID_OTHER")
			return h
		}(),
	} {
		if _, err := c.ParseNotification(header, []byte(body)); !errors.Is(err, wechatpay.ErrSignature) {
			t.Errorf("%s：%v", name, err)
		}
	}
	if _, err := c.ParseNotification(wechatpaytest.SignedHeader(body, now), []byte(body+" ")); !errors.Is(err, wechatpay.ErrSignature) {
		t.Errorf("请求体被改动：%v", err)
	}
	n.Resource.AssociatedData = "other"
	if _, err := c.DecryptTransaction(n); err == nil {
		t.Error("附加数据不符时解密失败")
	}
}

func TestInvokeParams(t *testing.T) {
	c := newClient(t, "")
	j, err := c.JSAPIParams("wxmp", "wx2014")
	if err != nil || j.Package != "prepay_id=wx2014" || j.SignType != "RSA" || j.TimeStamp != strconv.FormatInt(now.Unix(), 10) ||
		len(j.NonceStr) == 0 || len(j.NonceStr) > 32 {
		t.Fatalf("jsapi = %+v %v", j, err)
	}
	if !wechatpaytest.VerifyInvokeSign(j.PaySign, "wxmp", j.TimeStamp, j.NonceStr, "prepay_id=wx2014") {
		t.Error("paySign 验签失败")
	}
	a, err := c.AppParams("wxapp", "wx2014")
	if err != nil || a.PartnerID != mchID || a.Package != "Sign=WXPay" || a.PrepayID != "wx2014" {
		t.Fatalf("app = %+v %v", a, err)
	}
	if !wechatpaytest.VerifyInvokeSign(a.Sign, "wxapp", a.TimeStamp, a.NonceStr, "wx2014") {
		t.Error("sign 验签失败")
	}
}

func TestConfigValidate(t *testing.T) {
	if err := (wechatpay.Config{MchID: mchID, APIv3Key: "short"}).Validate(); err == nil {
		t.Error("APIv3 密钥不是 32 字节应当报错")
	}
}

func TestRefund(t *testing.T) {
	var got map[string]any
	reply := func(*http.Request) (int, string) {
		return 200, `{"refund_id":"50300","out_refund_no":"R1","transaction_id":"4200","out_trade_no":"N1","status":"PROCESSING",
			"create_time":"2026-11-28T10:00:00+08:00","amount":{"refund":1800,"total":5800,"currency":"CNY"}}`
	}
	s, c := newServer(t, func(r *http.Request, body []byte) (int, string) {
		got = nil
		_ = json.Unmarshal(body, &got)
		return reply(r)
	})
	ctx := t.Context()
	apply := wechatpay.RefundApply{OutTradeNo: "N1", OutRefundNo: "R1", Reason: "用户申请退款",
		NotifyURL: "https://api.example.com/v1/billing/notify/wechatpay", Refund: 1800, Total: 5800}
	r, err := c.CreateRefund(ctx, apply)
	if err != nil || r.RefundID != "50300" || r.State() != wechatpay.RefundProcessing || r.Amount.Refund != 1800 {
		t.Fatalf("refund = %+v %v", r, err)
	}
	amount := got["amount"].(map[string]any)
	if s.lastReq.Method != http.MethodPost || s.lastReq.URL.Path != "/v3/refund/domestic/refunds" ||
		got["out_trade_no"] != "N1" || got["out_refund_no"] != "R1" || got["reason"] != "用户申请退款" ||
		got["notify_url"] != apply.NotifyURL || amount["refund"] != float64(1800) || amount["total"] != float64(5800) ||
		amount["currency"] != "CNY" {
		t.Errorf("refund request = %s %v", s.lastReq.URL, got)
	}

	// 明确拒绝的错误码匹配 ErrRefundRejected，错误码仍能取出；余额不足只匹配 ErrBalanceInsufficient（充值后用原单号
	// 重试）；系统错误、频率限制、签名错误结果未知，都不匹配。
	for code, status := range map[string]int{"NOT_ENOUGH": 403, "INVALID_REQUEST": 400, "RESOURCE_NOT_EXISTS": 404,
		"USER_ACCOUNT_ABNORMAL": 403, "SYSTEM_ERROR": 500, "FREQUENCY_LIMITED": 429, "MCH_NOT_EXISTS": 404} {
		reply = func(*http.Request) (int, string) { return status, `{"code":"` + code + `","message":"x"}` }
		_, err := c.CreateRefund(ctx, apply)
		rejected := status < 500 && status != 429 && code != "MCH_NOT_EXISTS" && code != "NOT_ENOUGH"
		if errors.Is(err, wechatpay.ErrRefundRejected) != rejected {
			t.Errorf("%s：匹配 ErrRefundRejected 应为 %v：%v", code, rejected, err)
		}
		if errors.Is(err, wechatpay.ErrBalanceInsufficient) != (code == "NOT_ENOUGH") {
			t.Errorf("%s：匹配 ErrBalanceInsufficient 应为 %v：%v", code, code == "NOT_ENOUGH", err)
		}
		if apiErr, ok := errors.AsType[*wechatpay.APIError](err); !ok || apiErr.Code != code {
			t.Errorf("%s：错误码要能取出：%v", code, err)
		}
	}

	reply = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/missing") {
			return 404, `{"code":"RESOURCE_NOT_EXISTS","message":"退款单不存在"}`
		}
		return 200, `{"refund_id":"50300","out_refund_no":"R1","out_trade_no":"N1","status":"SUCCESS",
			"success_time":"2026-11-28T10:05:00+08:00","amount":{"refund":1800,"total":5800,"currency":"CNY"}}`
	}
	if r, err = c.QueryRefund(ctx, "R1"); err != nil || r.State() != wechatpay.RefundSuccess {
		t.Fatalf("query refund = %+v %v", r, err)
	}
	if s.lastReq.Method != http.MethodGet || s.lastReq.URL.RequestURI() != "/v3/refund/domestic/refunds/R1" || len(s.lastRaw) != 0 {
		t.Errorf("query refund request = %s %s", s.lastReq.Method, s.lastReq.URL)
	}
	if at, err := r.SucceededAt(); err != nil || !at.Equal(now.Add(5*time.Minute)) {
		t.Errorf("SucceededAt = %v %v", at, err)
	}
	if _, err := c.QueryRefund(ctx, "missing"); !errors.Is(err, wechatpay.ErrResourceNotExists) {
		t.Errorf("退款单不存在 = %v", err)
	}
}

func TestRefundNotification(t *testing.T) {
	c := newClient(t, "")
	var rf wechatpay.Refund
	rf.OutTradeNo, rf.OutRefundNo, rf.RefundID, rf.Status = "N1", "R1", "50300", wechatpay.RefundSuccess
	rf.SuccessTime, rf.Amount.Refund, rf.Amount.Total = now.Format(time.RFC3339), 1800, 5800
	h, body := wechatpaytest.RefundNotificationAt("EV-R1", wechatpay.EventRefundSuccess, rf, now)
	n, err := c.ParseNotification(h, body)
	if err != nil || !wechatpay.IsRefundEvent(n.EventType) || wechatpay.IsRefundEvent(wechatpay.EventTransactionSuccess) {
		t.Fatalf("notification = %+v %v", n, err)
	}
	got, err := c.DecryptRefund(n)
	if err != nil || got.MchID != mchID || got.OutRefundNo != "R1" || got.Status != "" || got.State() != wechatpay.RefundSuccess ||
		got.Amount.Refund != 1800 {
		t.Fatalf("通知里的状态在 refund_status：%+v %v", got, err)
	}
	if _, err := c.DecryptTransaction(n); err == nil {
		t.Error("退款通知不能按交易解密")
	}
	_, paid := wechatpaytest.NotificationAt("EV-1", wechatpaytest.Paid("wxapp", "N1", "4200", 5800, now), now)
	if n, err = c.ParseNotification(wechatpaytest.SignedHeader(string(paid), now), paid); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DecryptRefund(n); err == nil {
		t.Error("支付通知不能按退款解密")
	}
}
