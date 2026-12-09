//go:build integration

package app

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"
	"uuid"

	"app.local/internal/modules/billing"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
	"app.local/internal/platform/dbtx"
	"app.local/internal/platform/oauth"
	"app.local/internal/platform/payment/wechatxpay"
	"app.local/internal/platform/payment/wechatxpay/wechatxpaytest"
	"app.local/internal/platform/postgres/pgtest"
	"app.local/internal/platform/queue"
	"app.local/internal/platform/wechat/push"
)

// xpayMini 是小程序：code-<用户> 换出 openid-<用户>。
type xpayMini struct{}

func (xpayMini) AppID() string { return wechatxpaytest.AppID }
func (xpayMini) Session(_ context.Context, code string) (oauth.WeChatMiniSession, error) {
	return oauth.WeChatMiniSession{OpenID: "openid-" + code[len("code-"):], SessionKey: "sk"}, nil
}
func (xpayMini) AccessToken(context.Context) (string, error) { return wechatxpaytest.AccessToken, nil }
func (xpayMini) InvalidateAccessToken(string)                {}

// xpayOpenIDs 是 user 模块记下的小程序 openid（登录时写入）。
type xpayOpenIDs struct{}

func (xpayOpenIDs) WeChatOpenID(_ context.Context, userID, appid string) (string, error) {
	if appid != wechatxpaytest.AppID {
		return "", nil
	}
	return "openid-" + userID, nil
}

// pushReply 解开加密应答，返回 ErrCode（问询的答复返回 result_code）。
func pushReply(t *testing.T, ack domain.NotificationAck) map[string]any {
	t.Helper()
	if ack.Status != 200 {
		t.Fatalf("推送应答始终是 HTTP 200：%d %s", ack.Status, ack.Body)
	}
	var r push.Reply
	if err := json.Unmarshal(ack.Body, &r); err != nil {
		t.Fatalf("加密应答：%s", ack.Body)
	}
	codec, err := push.New(push.Config{AppID: wechatxpaytest.AppID, Token: wechatxpaytest.PushToken, EncodingAESKey: wechatxpaytest.EncodingAESKey})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"Encrypt": r.Encrypt})
	plain, err := codec.Decrypt(map[string][]string{"encrypt_type": {"aes"}, "msg_signature": {r.MsgSignature},
		"timestamp": {strconv.FormatInt(r.TimeStamp, 10)}, "nonce": {r.Nonce}}, body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(plain, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// 小程序虚拟支付在真实的 Postgres 上走通：下单（核对付款人、签名）→ 发货推送当场入账并应答成功 → 补做任务向微信确认发货；
// 推送丢失时由订单同步入账、补做任务调"通知已发货"；小程序后台退款的推送记账并收回；iOS 问询加密作答。
func TestBilling_WeChatXPay(t *testing.T) {
	ctx := t.Context()
	srv := wechatxpaytest.NewServer(t)
	for k, v := range map[string]string{
		"WECHATXPAY_OFFER_ID": wechatxpaytest.OfferID, "WECHATXPAY_APP_KEY": wechatxpaytest.AppKey, "WECHATXPAY_SANDBOX": "true",
		"WECHATXPAY_PUSH_TOKEN": wechatxpaytest.PushToken, "WECHATXPAY_PUSH_AES_KEY": wechatxpaytest.EncodingAESKey,
		"WECHATXPAY_BASE_URL": srv.URL,
	} {
		t.Setenv(k, v)
	}
	in := newZeroInfra()
	pool := pgtest.Pool(t, migrationSources()...)
	in.Pool, in.DBTx = pool, dbtx.NewHandle(pool)
	insertClient, err := queue.NewClient(pool, nil, nil, in.Logger, in.Tracer)
	if err != nil {
		t.Fatal(err)
	}
	in.Queue = queue.NewInserter(insertClient, in.DBTx)
	m := billing.New(billing.Deps{DB: in.DBTx, Config: testModuleConfigs(t).Billing, Queue: in.Queue, Logger: in.Logger,
		Channels: billing.ChannelDeps{WeChatMini: xpayMini{}, WeChatOpenIDs: xpayOpenIDs{}}})
	domaintest.Define(m.Service)
	svc := m.Service

	p := &domain.Product{Code: "topup_credits", Kind: domain.ProductConsumable, Title: "充值", Status: domain.ProductActive,
		Grants: []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 100, Kind: domain.BucketTopup}}}
	if err := svc.CreateProduct(ctx, p); err != nil {
		t.Fatal(err)
	}
	l := &domain.Listing{ProductID: p.ID, Channel: "wechatxpay", ExternalRef: map[string]string{"productId": "item-topup"},
		PriceSource: domain.PriceMerchant, Status: domain.ListingActive, Prices: []domain.Price{{Currency: "CNY", AmountCents: 600}}}
	if err := svc.CreateListing(ctx, l); err != nil {
		t.Fatal(err)
	}
	mini := domain.ClientContext{Platform: "wechat-miniprogram", OS: "android"}
	order := func(user string) *domain.Order {
		t.Helper()
		o, err := svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: uuid.NewV7().String(), Client: mini,
			PayerCredential: "code-" + user})
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	get := func(o *domain.Order) *domain.Order {
		t.Helper()
		got, err := svc.Order(ctx, o.UserID, o.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	credits := func(user string) int64 {
		t.Helper()
		bs, err := svc.Balances(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range bs {
			if b.Key == "credits" {
				return b.Total
			}
		}
		return 0
	}
	notify := func(event any) domain.NotificationAck {
		t.Helper()
		q, body := wechatxpaytest.Push(t, event)
		ack, err := svc.ReceiveNotification(ctx, "wechatxpay", domain.RawNotification{Query: q, Body: body})
		if err != nil {
			t.Fatal(err)
		}
		return ack
	}
	paidTime := time.Now().Add(-2 * time.Minute).Unix()

	user := uuid.NewV7().String()
	o := order(user)
	if got := get(o); got.Payer != "openid-"+user || !got.Sandbox || got.ClientPayload["signData"] == nil {
		t.Fatalf("订单记下付款人、环境和调起参数：%+v", got)
	}
	deliver := map[string]any{"Event": wechatxpay.EventGoodsDeliver, "OutTradeNo": o.Number(), "Env": 1}
	if r := pushReply(t, notify(deliver)); r["ErrCode"] != 1.0 {
		t.Fatalf("还没支付时回失败：%v", r)
	}
	srv.SetOrder(wechatxpay.Order{OrderID: o.Number(), Status: wechatxpay.StatusPaid, PaidFee: 600, PaidTime: paidTime, WxOrderID: "wx-1"})
	for range 2 {
		if r := pushReply(t, notify(deliver)); r["ErrCode"] != 0.0 {
			t.Fatalf("入账发放后回成功：%v", r)
		}
	}
	if got := get(o); got.Status != domain.OrderPaid || got.Fulfillment != domain.FulfillmentDelivered || got.ChannelTxnID != "wx-1" ||
		credits(user) != 100 {
		t.Fatalf("入账一次、发放一次：%+v %d", got, credits(user))
	}
	srv.SetOrder(wechatxpay.Order{OrderID: o.Number(), Status: wechatxpay.StatusProvided, PaidFee: 600, PaidTime: paidTime, WxOrderID: "wx-1"})

	// 推送丢失：订单同步入账，确认发货（通知已发货）。
	lost := order(user)
	srv.SetOrder(wechatxpay.Order{OrderID: lost.Number(), Status: wechatxpay.StatusPaid, PaidFee: 600, PaidTime: paidTime, WxOrderID: "wx-2"})
	if err := svc.SyncOrder(ctx, lost.ID); err != nil {
		t.Fatal(err)
	}
	// 查单入账的那笔在订单同步里已确认发货；推送应答过的那笔由补做扫描入队、核实。
	if n, err := svc.ConfirmDueDeliveries(ctx); err != nil || n != 1 {
		t.Fatalf("入队一笔确认发货：%d %v", n, err)
	}
	var queued string
	if err := pool.QueryRow(ctx, `SELECT args->>'order_id' FROM river_job WHERE kind = 'billing_order_sync'`).Scan(&queued); err != nil || queued != o.ID {
		t.Fatalf("入队的对齐任务：%s %v", queued, err)
	}
	if err := svc.SyncOrder(ctx, queued); err != nil { // worker 执行入队的 billing_order_sync
		t.Fatal(err)
	}
	if get(o).DeliveryConfirmedAt == nil || get(lost).DeliveryConfirmedAt == nil || len(srv.Provided) != 1 || srv.Provided[0] != lost.Number() {
		t.Fatalf("推送应答过的只核实，查单入账的调通知已发货：%v", srv.Provided)
	}

	// 小程序后台退款：退款推送记账、收回；重推只记一次。
	refund := map[string]any{"Event": wechatxpay.EventRefund, "WxRefundId": "wxrf-1", "MchOrderId": o.Number(), "MchRefundId": "mp-manual-1",
		"RefundFee": 600, "RetCode": 0, "RefundSuccTimestamp": time.Now().Unix()}
	for range 2 {
		if r := pushReply(t, notify(refund)); r["ErrCode"] != 0.0 {
			t.Fatalf("退款推送进收件箱后回成功：%v", r)
		}
	}
	rows, err := pool.Query(ctx, `SELECT id FROM channel_notifications WHERE channel = 'wechatxpay'`)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if len(ids) != 1 {
		t.Fatalf("同一条退款推送只入库一次，发货推送不入库：%d", len(ids))
	}
	if err := svc.HandleChannelNotification(ctx, ids[0]); err != nil {
		t.Fatal(err)
	}
	rs, err := svc.OrderRefunds(ctx, o.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 || rs[0].Initiator != domain.RefundByChannel || rs[0].ChannelRefundID != "wxrf-1" || get(o).RefundedCents != 600 ||
		credits(user) != 100 {
		t.Fatalf("渠道发起的退款记账、收回这一单的额度：%+v %d", rs, credits(user))
	}

	ack := notify(map[string]any{"Event": wechatxpay.EventIOSRefundInquiry, "pay_order_id": "p1"})
	if r := pushReply(t, ack); r["result_code"] != 0.0 || r["evidence"] == "" {
		t.Fatalf("iOS 退款问询加密作答：%v", r)
	}
}
