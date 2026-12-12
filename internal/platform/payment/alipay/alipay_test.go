package alipay_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"app.local/internal/platform/crypto"
	"app.local/internal/platform/payment/alipay"
	"app.local/internal/platform/payment/alipay/alipaytest"
)

var now = time.Date(2026, 11, 28, 2, 0, 0, 0, time.UTC) // 北京时间 10:00

func newClient(t *testing.T, gateway string) *alipay.Client {
	t.Helper()
	priv, err := crypto.ParseRSAPrivateKey(alipaytest.PrivateKey())
	if err != nil {
		t.Fatal(err)
	}
	pub, err := crypto.ParseRSAPublicKey(alipaytest.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	cfg := alipay.Config{AppID: alipaytest.AppID, PrivateKey: priv, AlipayPublicKey: pub, SellerID: alipaytest.SellerID,
		Gateway: gateway, Now: func() time.Time { return now }}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	c, err := alipay.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func pay() alipay.Pay {
	return alipay.Pay{OutTradeNo: "01KB0000000000000000000000", TotalCents: 5800, Subject: "Pro 会员卡",
		TimeExpire: now.Add(30 * time.Minute), NotifyURL: "https://api.example.com/v1/billing/notify/alipay",
		ReturnURL: "https://www.example.com/pay/done", QuitURL: "https://www.example.com/pay"}
}

// biz 取签名参数里的 biz_content。
func biz(t *testing.T, params url.Values) map[string]any {
	t.Helper()
	var b map[string]any
	if err := json.Unmarshal([]byte(params.Get("biz_content")), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPayStrings(t *testing.T) {
	c := newClient(t, alipay.DefaultGateway)
	for _, tc := range []struct {
		name, method, product string
		build                 func(alipay.Pay) (string, error)
		isURL                 bool
	}{
		{"电脑网站", "alipay.trade.page.pay", "FAST_INSTANT_TRADE_PAY", c.PagePayURL, true},
		{"手机网站", "alipay.trade.wap.pay", "QUICK_WAP_WAY", c.WapPayURL, true},
		{"App", "alipay.trade.app.pay", "QUICK_MSECURITY_PAY", c.AppOrderString, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := tc.build(pay())
			if err != nil {
				t.Fatal(err)
			}
			query := s
			if tc.isURL {
				u, err := url.Parse(s)
				if err != nil || u.Scheme+"://"+u.Host+u.Path != alipay.DefaultGateway {
					t.Fatalf("跳转地址 = %s", s)
				}
				query = u.RawQuery
			}
			params, err := url.ParseQuery(query)
			if err != nil {
				t.Fatal(err)
			}
			if !alipaytest.VerifyParams(params) {
				t.Fatal("签名验证不过（sign_type 参与签名）")
			}
			b := biz(t, params)
			if params.Get("method") != tc.method || params.Get("timestamp") != "2026-11-28 10:00:00" || params.Get("version") != "1.0" ||
				params.Get("notify_url") != "https://api.example.com/v1/billing/notify/alipay" ||
				b["total_amount"] != "58.00" || b["product_code"] != tc.product || b["time_expire"] != "2026-11-28 10:30:00" ||
				b["out_trade_no"] != "01KB0000000000000000000000" || b["subject"] != "Pro 会员卡" {
				t.Errorf("参数 = %v %v", params, b)
			}
			if tc.isURL != (params.Get("return_url") != "") {
				t.Errorf("网页支付才带 return_url：%v", params.Get("return_url"))
			}
			if (tc.method == "alipay.trade.wap.pay") != (b["quit_url"] != nil) {
				t.Errorf("手机网站支付才带 quit_url：%v", b)
			}
		})
	}
}

func TestQueryAndClose(t *testing.T) {
	srv := alipaytest.NewServer(t)
	c := newClient(t, srv.URL)
	ctx := t.Context()
	_, err := c.Query(ctx, "N1")
	if !errors.Is(err, alipay.ErrTradeNotExist) {
		t.Fatalf("还没创单：%v", err)
	}
	// 子错误码作为出站指标的 error_type，付款前查单的 ACQ.TRADE_NOT_EXIST 能在告警里排除；前缀只由 httpclient 加一次。
	if apiErr, ok := errors.AsType[*alipay.APIError](err); !ok || apiErr.ErrorType() != "ACQ.TRADE_NOT_EXIST" {
		t.Errorf("ErrorType = %v", err)
	}
	if !strings.HasPrefix(err.Error(), "alipay alipay.trade.query: code ") {
		t.Errorf("服务名重复：%v", err)
	}
	if got := (&alipay.APIError{Code: "20001", SubCode: ""}).ErrorType(); got != "20001" {
		t.Errorf("没有子错误码时用网关错误码：%q", got)
	}
	if err := c.Close(ctx, "N1"); !errors.Is(err, alipay.ErrTradeNotExist) {
		t.Fatalf("还没创单时关单：%v", err)
	}
	srv.Open("N1", 5800)
	tr, err := c.Query(ctx, "N1")
	if err != nil || tr.TradeStatus != alipay.TradeWaitBuyerPay || alipay.Paid(tr.TradeStatus) {
		t.Fatalf("等待付款：%+v %v", tr, err)
	}
	if err := c.Close(ctx, "N1"); err != nil || srv.Status("N1") != alipay.TradeClosed {
		t.Fatalf("关单：%v", err)
	}
	srv.Pay("N2", "2026112822001", 5800, now)
	tr, err = c.Query(ctx, "N2")
	if err != nil || !alipay.Paid(tr.TradeStatus) || tr.TradeNo != "2026112822001" || tr.TotalAmount != "58.00" {
		t.Fatalf("已付款：%+v %v", tr, err)
	}
	err = c.Close(ctx, "N2")
	if apiErr, ok := errors.AsType[*alipay.APIError](err); !ok || apiErr.SubCode != "ACQ.TRADE_STATUS_ERROR" {
		t.Fatalf("已付款不能关单：%v", err)
	}
}

// 响应签名不对（支付宝公钥配错）时拒绝；原文里有 \/ 时按 / 再验一次（官方 SDK 的做法）。
func TestResponseVerification(t *testing.T) {
	srv := alipaytest.NewServer(t)
	srv.Pay("N1", "T1", 100, now)
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&other.PublicKey)
	wrong, _ := crypto.ParseRSAPublicKey(base64.StdEncoding.EncodeToString(der))
	priv, _ := crypto.ParseRSAPrivateKey(alipaytest.PrivateKey())
	c, err := alipay.New(alipay.Config{AppID: alipaytest.AppID, PrivateKey: priv, AlipayPublicKey: wrong, SellerID: alipaytest.SellerID, Gateway: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Query(t.Context(), "N1"); !errors.Is(err, alipay.ErrSignature) {
		t.Fatalf("公钥不对：%v", err)
	}

	escaped := `{"code":"10000","msg":"Success","out_trade_no":"N1","trade_status":"TRADE_SUCCESS","total_amount":"1.00","trade_no":"http:\/\/x"}`
	signed := `{"code":"10000","msg":"Success","out_trade_no":"N1","trade_status":"TRADE_SUCCESS","total_amount":"1.00","trade_no":"http://x"}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"alipay_trade_query_response":` + escaped + `,"sign":"` + alipaytest.Sign(signed) + `"}`))
	}))
	t.Cleanup(ts.Close)
	tr, err := newClient(t, ts.URL).Query(t.Context(), "N1")
	if err != nil || tr.TradeNo != "http://x" {
		t.Fatalf("\\/ 按 / 再验一次：%+v %v", tr, err)
	}
}

func TestNotification(t *testing.T) {
	c := newClient(t, "")
	fields := alipaytest.Paid("notify-1", "N1", "2026112822001", 5800, now)
	n, err := c.ParseNotification(alipaytest.Notification(fields))
	if err != nil || n.NotifyID != "notify-1" || n.TradeNo != "2026112822001" || n.TotalCents != 5800 || !alipay.Paid(n.TradeStatus) {
		t.Fatalf("通知 = %+v %v", n, err)
	}
	if at, err := alipay.ParseTime(n.GmtPayment); err != nil || !at.Equal(now) {
		t.Errorf("付款时间按北京时间解析：%v %v", at, err)
	}
	body := alipaytest.Notification(fields)
	tampered, _ := url.ParseQuery(string(body))
	tampered.Set("total_amount", "0.01")
	if _, err := c.ParseNotification([]byte(tampered.Encode())); !errors.Is(err, alipay.ErrSignature) {
		t.Errorf("金额被改：%v", err)
	}
	other := alipaytest.Paid("notify-2", "N1", "T", 5800, now)
	other.Set("seller_id", "2088999999999999")
	if _, err := c.ParseNotification(alipaytest.Notification(other)); !errors.Is(err, alipay.ErrSignature) {
		t.Errorf("不是本商户的收款：%v", err)
	}
}

func TestAmountAndConfig(t *testing.T) {
	for cents, s := range map[int64]string{5800: "58.00", 1: "0.01", 12345: "123.45", 0: "0.00"} {
		if got := alipay.FormatAmount(cents); got != s {
			t.Errorf("FormatAmount(%d) = %s", cents, got)
		}
		if got, err := alipay.ParseAmount(s); err != nil || got != cents {
			t.Errorf("ParseAmount(%s) = %d %v", s, got, err)
		}
	}
	if got, err := alipay.ParseAmount("58.5"); err != nil || got != 5850 {
		t.Errorf("一位小数：%d %v", got, err)
	}
	for _, bad := range []string{"", "1.234", "-1.00", "abc", ".5"} {
		if _, err := alipay.ParseAmount(bad); err == nil {
			t.Errorf("ParseAmount(%q) 应当报错", bad)
		}
	}
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	if err := (alipay.Config{AppID: "x", PrivateKey: k, AlipayPublicKey: &k.PublicKey, SellerID: "123"}).Validate(); err == nil {
		t.Error("seller_id 不是 2088 开头应当报错")
	}
}

func TestRefund(t *testing.T) {
	srv := alipaytest.NewServer(t)
	c := newClient(t, srv.URL)
	ctx := t.Context()
	apply := alipay.RefundApply{OutTradeNo: "N1", OutRequestNo: "R1", Cents: 1800, Reason: "用户申请退款"}
	if _, err := c.Refund(ctx, apply); !errors.Is(err, alipay.ErrRefundRejected) || !errors.Is(err, alipay.ErrTradeNotExist) {
		t.Fatalf("交易不存在时拒绝退款：%v", err)
	}
	if r, err := c.QueryRefund(ctx, "N1", "R1"); !errors.Is(err, alipay.ErrTradeNotExist) {
		t.Fatalf("交易不存在时查询退款：%+v %v", r, err)
	}
	srv.Pay("N1", "2026112822001", 5800, now)
	if r, err := c.QueryRefund(ctx, "N1", "R1"); err != nil || r.RefundStatus != "" {
		t.Fatalf("没退过款：查询成功但没有 refund_status：%+v %v", r, err)
	}
	r, err := c.Refund(ctx, apply)
	if err != nil || !r.Refunded() || r.RefundFee != "18.00" || r.GmtRefundPay == "" {
		t.Fatalf("退款：%+v %v", r, err)
	}
	req := srv.Requests[len(srv.Requests)-1]
	if b := biz(t, req); req.Get("method") != "alipay.trade.refund" || b["out_trade_no"] != "N1" || b["out_request_no"] != "R1" ||
		b["refund_amount"] != "18.00" || b["refund_reason"] != "用户申请退款" {
		t.Errorf("退款参数 = %v", b)
	}
	if r, err := c.Refund(ctx, apply); err != nil || r.Refunded() || srv.Refunds("N1") != 1 {
		t.Fatalf("同一个请求号重试只退一次，fund_change 为 N：%+v %v", r, err)
	}
	q, err := c.QueryRefund(ctx, "N1", "R1")
	if err != nil || q.RefundStatus != alipay.RefundStatusSuccess || q.RefundAmount != "18.00" || q.GmtRefundPay == "" {
		t.Fatalf("查询退款：%+v %v", q, err)
	}
	if b := biz(t, srv.Requests[len(srv.Requests)-1]); b["out_request_no"] != "R1" || len(b["query_options"].([]any)) != 1 ||
		b["query_options"].([]any)[0] != "gmt_refund_pay" {
		t.Errorf("查询参数要带退款时间的 query_options：%v", b)
	}

	// 明确拒绝的子错误码匹配 ErrRefundRejected；卖家余额不足只匹配 ErrBalanceInsufficient（充值后用原请求号重试）；系统
	// 错误和请求号金额不一致结果未知，都不匹配。
	for subCode, rejected := range map[string]bool{"ACQ.SELLER_BALANCE_NOT_ENOUGH": false, "ACQ.TRADE_HAS_FINISHED": true,
		"ACQ.TRADE_NOT_ALLOW_REFUND": true, "ACQ.SYSTEM_ERROR": false, "ACQ.DISCORDANT_REPEAT_REQUEST": false} {
		srv.RejectRefund(subCode)
		_, err := c.Refund(ctx, alipay.RefundApply{OutTradeNo: "N1", OutRequestNo: "R2", Cents: 100})
		if errors.Is(err, alipay.ErrRefundRejected) != rejected {
			t.Errorf("%s：匹配 ErrRefundRejected 应为 %v：%v", subCode, rejected, err)
		}
		if insufficient := subCode == "ACQ.SELLER_BALANCE_NOT_ENOUGH"; errors.Is(err, alipay.ErrBalanceInsufficient) != insufficient {
			t.Errorf("%s：匹配 ErrBalanceInsufficient 应为 %v：%v", subCode, insufficient, err)
		}
		if apiErr, ok := errors.AsType[*alipay.APIError](err); !ok || apiErr.SubCode != subCode {
			t.Errorf("%s：子错误码要能取出：%v", subCode, err)
		}
	}
	srv.RejectRefund("")
	if _, err := c.Refund(ctx, alipay.RefundApply{OutTradeNo: "N1", OutRequestNo: "R3", Cents: 4001}); !errors.Is(err, alipay.ErrRefundRejected) {
		t.Errorf("累计超过订单金额：%v", err)
	}
	if r, err := c.Refund(ctx, alipay.RefundApply{OutTradeNo: "N1", OutRequestNo: "R3", Cents: 4000}); err != nil || !r.Refunded() ||
		r.RefundFee != "58.00" || srv.Status("N1") != alipay.TradeClosed {
		t.Fatalf("退完：%+v %v", r, err)
	}
}

func TestRefundNotification(t *testing.T) {
	c := newClient(t, "")
	n, err := c.ParseNotification(alipaytest.Notification(alipaytest.Refunded("notify-r1", "N1", "T1", "R1", 5800, 1800, now)))
	if err != nil || !n.IsRefund() || n.OutBizNo != "R1" || n.RefundFee != "18.00" || n.GmtRefund == "" || n.TradeStatus != alipay.TradeSuccess {
		t.Fatalf("部分退款后的通知：%+v %v", n, err)
	}
	n, err = c.ParseNotification(alipaytest.Notification(alipaytest.Refunded("notify-r2", "N1", "T1", "R2", 5800, 5800, now)))
	if err != nil || !n.IsRefund() || n.TradeStatus != alipay.TradeClosed {
		t.Fatalf("全额退款后的通知：%+v %v", n, err)
	}
	if n, err := c.ParseNotification(alipaytest.Notification(alipaytest.Paid("notify-1", "N1", "T1", 5800, now))); err != nil || n.IsRefund() {
		t.Errorf("付款通知不是退款：%+v %v", n, err)
	}
}
