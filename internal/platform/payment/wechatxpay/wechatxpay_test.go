package wechatxpay_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"

	"app.local/internal/platform/payment/wechatxpay"
	"app.local/internal/platform/payment/wechatxpay/wechatxpaytest"
	"app.local/internal/platform/wechat/miniapp"
)

func newClient(t *testing.T, srv *wechatxpaytest.Server, sandbox bool) *wechatxpay.Client {
	t.Helper()
	tokens, err := miniapp.New(miniapp.Config{AppID: wechatxpaytest.AppID, Secret: "s", APIBase: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	c, err := wechatxpay.New(wechatxpay.Config{OfferID: wechatxpaytest.OfferID, AppKey: wechatxpaytest.AppKey, Sandbox: sandbox, BaseURL: srv.URL}, tokens)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func mac(key, data string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(data))
	return hex.EncodeToString(m.Sum(nil))
}

// 调起参数：两个签名签的是同一串 signData，字段名、环境、币种与官方一致；优惠价低于道具价才带。
func TestInvoke(t *testing.T) {
	c := newClient(t, wechatxpaytest.NewServer(t), true)
	inv, err := c.Invoke(wechatxpay.Purchase{ProductID: "vip_month", Quantity: 2, GoodsPrice: 3000, SellingPrice: 2500,
		OutTradeNo: "01ORDERNUMBER", Attach: "order-id"}, "session-key")
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	if err := json.Unmarshal([]byte(inv.SignData), &d); err != nil {
		t.Fatal(err)
	}
	if d["offerId"] != wechatxpaytest.OfferID || d["buyQuantity"] != float64(2) || d["env"] != float64(1) || d["currencyType"] != "CNY" ||
		d["productId"] != "vip_month" || d["goodsPrice"] != float64(3000) || d["activitySellingPrice"] != float64(2500) ||
		d["outTradeNo"] != "01ORDERNUMBER" || d["attach"] != "order-id" {
		t.Fatalf("signData = %s", inv.SignData)
	}
	if inv.Mode != "short_series_goods" || inv.PaySig != mac(wechatxpaytest.AppKey, "requestVirtualPayment&"+inv.SignData) ||
		inv.Signature != mac("session-key", inv.SignData) {
		t.Fatalf("签名 = %+v", inv)
	}
	full, err := c.Invoke(wechatxpay.Purchase{ProductID: "p", Quantity: 1, GoodsPrice: 3000, SellingPrice: 3000, OutTradeNo: "o"}, "k")
	var fd map[string]any
	if err != nil || json.Unmarshal([]byte(full.SignData), &fd) != nil || fd["activitySellingPrice"] != nil {
		t.Fatalf("原价不带优惠价：%s %v", full.SignData, err)
	}
	if _, err := c.Invoke(wechatxpay.Purchase{}, ""); err == nil {
		t.Fatal("没有 session_key 不能签")
	}
}

// 查单带 pay_sig、openid、env；通知已发货只带 access_token（假服务器断言）；errcode 原样返回。
func TestQueryAndProvide(t *testing.T) {
	srv := wechatxpaytest.NewServer(t)
	c := newClient(t, srv, false)
	srv.SetOrder(wechatxpay.Order{OrderID: "o1", Status: wechatxpay.StatusPaid, PaidFee: 3000, WxOrderID: "wx-1"})
	o, err := c.QueryOrder(t.Context(), "openid-1", "o1")
	if err != nil || !o.Paid() || o.PaidFee != 3000 || o.WxOrderID != "wx-1" {
		t.Fatalf("查单 = %+v %v", o, err)
	}
	if err := c.NotifyProvideGoods(t.Context(), "o1"); err != nil {
		t.Fatal(err)
	}
	if o, _ := srv.Order("o1"); o.Status != wechatxpay.StatusProvided {
		t.Fatalf("通知后已发货：%+v", o)
	}
	srv.QueryErr = 268490001
	var apiErr *wechatxpay.APIError
	if _, err := c.QueryOrder(t.Context(), "bad", "o1"); !errors.As(err, &apiErr) || apiErr.Code != 268490001 {
		t.Fatalf("errcode 原样返回：%v", err)
	}
}

func TestParseEvent(t *testing.T) {
	e, err := wechatxpay.ParseEvent([]byte(`{"Event":"xpay_refund_notify","WxRefundId":"wr1","MchRefundId":"","MchOrderId":"o1","RefundFee":100,"RetCode":0}`))
	if err != nil || e.Event != wechatxpay.EventRefund || e.WxRefundID != "wr1" || e.MchOrderID != "o1" || e.RefundFee != 100 {
		t.Fatalf("%+v %v", e, err)
	}
	e, err = wechatxpay.ParseEvent([]byte(`{"Event":"xpay_subscribe_ios_refund_query_notify","pay_order_id":"o2","provide_status":"1"}`))
	if err != nil || e.PayOrderID != "o2" || e.ProvideStatus != "1" {
		t.Fatalf("%+v %v", e, err)
	}
}

// 官方文档"签名详解"里的参考向量（Python 脚本的两条 assert）。
func TestSignatures_OfficialVectors(t *testing.T) {
	body := []byte(`{"openid": "xxx", "user_ip": "127.0.0.1", "env": 0}`)
	if got := wechatxpay.PaySig("12345", "/xpay/query_user_balance", body); got != "c37809f27c6d7fd1837ad2500a04512b66b34fd793a39a385fade56dca89a4b5" {
		t.Errorf("pay_sig = %s", got)
	}
	if got := wechatxpay.UserSignature("9hAb/NEYUlkaMBEsmFgzig==", body); got != "089d9e8dc5d308977360c4b79ec600a93d736802802a807d634192328032f6c7" {
		t.Errorf("signature = %s", got)
	}
}

// 微信说 access_token 失效（40001）时丢掉缓存，下一次调用重新取，不等本地记的过期时间。
func TestQueryOrder_InvalidTokenRefetches(t *testing.T) {
	srv := wechatxpaytest.NewServer(t)
	c := newClient(t, srv, true)
	srv.QueryErr = 40001
	if _, err := c.QueryOrder(t.Context(), "o1", "n1"); err == nil {
		t.Fatal("token 失效时报错")
	}
	srv.QueryErr = 0
	srv.SetOrder(wechatxpay.Order{OrderID: "n1", Status: wechatxpay.StatusCreated})
	if _, err := c.QueryOrder(t.Context(), "o1", "n1"); err != nil || srv.Tokens != 2 {
		t.Fatalf("重新取 token：%v，取了 %d 次", err, srv.Tokens)
	}
}
