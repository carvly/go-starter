package channel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"app.local/internal/config"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/oauth"
	"app.local/internal/platform/payment/wechatxpay"
	"app.local/internal/platform/wechat/push"
)

// WeChatXPayName 是微信小程序虚拟支付（道具直购）的渠道编码。
const WeChatXPayName = "wechatxpay"

// WeChatXPayProductRefKey 是上架项 external_ref 里道具 ID 的 key。
const WeChatXPayProductRefKey = "productId"

// 小程序虚拟支付的支付场景：按客户端系统区分，ios 走 Apple 支付（最低 1 元、没有沙箱）。
const (
	WeChatXPayIOS   = "miniprogram_ios"
	WeChatXPayOther = "miniprogram_other"
)

var weChatXPayScenes = []string{WeChatXPayIOS, WeChatXPayOther}

// weChatXPayMinIOSUnitCents 是 iOS 上道具单价的下限（Apple 支付最低 1 元）。
const weChatXPayMinIOSUnitCents = 100

// WeChatMini 是小程序的服务端能力，由组合根用小程序登录的配置（WECHAT_MINI_*）构造，与登录共用一个小程序；没配小程序时为 nil。
type WeChatMini interface {
	AppID() string
	// Session 用 wx.login 的 code 换 openid 和 session_key；微信拒绝这个 code 时返回 oauth.ErrCodeRejected。
	Session(ctx context.Context, code string) (oauth.WeChatMiniSession, error)
	AccessToken(ctx context.Context) (string, error)
	InvalidateAccessToken(token string)
}

// WeChatXPayConfig 是小程序虚拟支付的配置，按外部系统命名。一个部署只用一个环境（沙箱或现网）、一个 AppKey：小程序只有一个
// 推送地址，所以一个小程序只对应一个部署。
type WeChatXPayConfig struct {
	OfferID string
	// AppKey 是小程序后台「虚拟支付 - 基础配置」里与 Sandbox 对应环境的 AppKey。
	AppKey string
	// Sandbox 是 true 或 false：本部署走沙箱还是现网。
	Sandbox string
	// PushToken、PushAESKey 是小程序后台「消息推送」的 Token 和 EncodingAESKey（安全模式、JSON）。
	PushToken  string
	PushAESKey string
	// BaseURL 为空时用微信的正式地址，测试换成假服务器。
	BaseURL string
}

var weChatXPayEnv = []envVar[WeChatXPayConfig]{
	{"WECHATXPAY_OFFER_ID", func(c *WeChatXPayConfig) any { return &c.OfferID }, false},
	{"WECHATXPAY_APP_KEY", func(c *WeChatXPayConfig) any { return &c.AppKey }, true},
	{"WECHATXPAY_SANDBOX", func(c *WeChatXPayConfig) any { return &c.Sandbox }, false},
	{"WECHATXPAY_PUSH_TOKEN", func(c *WeChatXPayConfig) any { return &c.PushToken }, true},
	{"WECHATXPAY_PUSH_AES_KEY", func(c *WeChatXPayConfig) any { return &c.PushAESKey }, true},
	{"WECHATXPAY_BASE_URL", func(c *WeChatXPayConfig) any { return &c.BaseURL }, false},
}

// WeChatXPay 是小程序虚拟支付渠道的定义。
type WeChatXPay struct{}

func (WeChatXPay) Name() string { return WeChatXPayName }

func (WeChatXPay) Scenes() []string { return weChatXPayScenes }

func (WeChatXPay) EnvVars() []string { return envNames(weChatXPayEnv) }

// Load 读 WECHATXPAY_* 环境变量：全部没配时渠道不启用，配了任何一项就要求配齐（WECHATXPAY_BASE_URL 除外）。
func (d WeChatXPay) Load(src *config.Source) (Settings, error) {
	var cfg WeChatXPayConfig
	if err := loadEnv(src, weChatXPayEnv, &cfg); err != nil {
		return Settings{}, err
	}
	return d.Settings(cfg)
}

// Settings 校验配置并给出构造函数；Load 和测试共用。小程序本身（AppID、AppSecret）在构造时由 Deps.WeChatMini 给出，启用了
// 本渠道却没配小程序时拒绝启动。
func (d WeChatXPay) Settings(cfg WeChatXPayConfig) (Settings, error) {
	redacted, anySet := redactEnv(weChatXPayEnv, &cfg)
	if !anySet {
		return Settings{Redacted: redacted, New: func(Deps) domain.Channel { return &weChatXPay{} }}, nil
	}
	if cfg.OfferID == "" || cfg.AppKey == "" || cfg.PushToken == "" || cfg.PushAESKey == "" {
		return Settings{}, errors.New("WECHATXPAY_OFFER_ID, WECHATXPAY_APP_KEY, WECHATXPAY_PUSH_TOKEN and WECHATXPAY_PUSH_AES_KEY are all required")
	}
	sandbox, err := strconv.ParseBool(cfg.Sandbox)
	if err != nil {
		return Settings{}, errors.New("WECHATXPAY_SANDBOX must be true or false")
	}
	if _, err := push.New(push.Config{AppID: "-", Token: cfg.PushToken, EncodingAESKey: cfg.PushAESKey}); err != nil {
		return Settings{}, fmt.Errorf("WECHATXPAY_PUSH_*: %w", err)
	}
	pc := wechatxpay.Config{OfferID: cfg.OfferID, AppKey: cfg.AppKey, Sandbox: sandbox, BaseURL: cfg.BaseURL}
	return Settings{Enabled: true, Redacted: redacted, New: func(deps Deps) domain.Channel {
		if deps.WeChatMini == nil {
			panic("billing: WECHATXPAY_* is set but the mini program (WECHAT_MINI_APP_ID, WECHAT_MINI_SECRET) is not configured")
		}
		pc.Metrics = deps.HTTPClientMetrics
		client, err := wechatxpay.New(pc, deps.WeChatMini)
		if err != nil {
			panic("billing: wechatxpay config passed Settings but does not build: " + err.Error())
		}
		codec, err := push.New(push.Config{AppID: deps.WeChatMini.AppID(), Token: cfg.PushToken, EncodingAESKey: cfg.PushAESKey})
		if err != nil {
			panic("billing: wechatxpay push config passed Settings but does not build: " + err.Error())
		}
		return &weChatXPay{client: client, push: codec, mini: deps.WeChatMini, openIDs: deps.WeChatOpenIDs}
	}}, nil
}

// weChatXPay 实现 Checkout、NotificationParser、EndpointVerifier、DeliveryConfirmer、ProductRefs、AmountFloor、
// ChannelRefundReporter。没有关单接口，不实现 Closer；退款接口要用户态签名（后台退款时拿不到 session_key），不实现 Refunder：
// 退款在小程序后台做，结果由退款推送记账。没启用时 client 为 nil，只登记不调用。
type weChatXPay struct {
	client  *wechatxpay.Client
	push    *push.Codec
	mini    WeChatMini
	openIDs WeChatOpenIDs
	// now 为 nil 时用 time.Now，测试用它固定时钟。
	now func() time.Time
}

var (
	_ domain.Checkout              = (*weChatXPay)(nil)
	_ domain.EndpointVerifier      = (*weChatXPay)(nil)
	_ domain.DeliveryConfirmer     = (*weChatXPay)(nil)
	_ domain.ProductRefs           = (*weChatXPay)(nil)
	_ domain.RefundGuide           = (*weChatXPay)(nil)
	_ domain.AmountFloor           = (*weChatXPay)(nil)
	_ domain.ChannelRefundReporter = (*weChatXPay)(nil)
)

func (c *weChatXPay) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (*weChatXPay) Name() string  { return WeChatXPayName }
func (*weChatXPay) Title() string { return "微信小程序虚拟支付" }

// Currencies：小程序虚拟支付只收人民币。
func (WeChatXPay) Currencies() []string { return []string{"CNY"} }

func (*weChatXPay) ProductRefKeys() []domain.RefKey {
	return []domain.RefKey{{Key: WeChatXPayProductRefKey, Title: "道具 ID",
		Hint: "小程序后台「虚拟支付 - 道具管理」里这个商品对应的道具 ID。上架项的价格必须与道具的价格完全一致，否则用户付款时会提示“商品价格有调整”。"}}
}

func (*weChatXPay) RefundGuide() string {
	return "在小程序后台「虚拟支付 - 交易订单」找到这笔订单退款；iOS 上的订单只能由用户向 Apple 申请。退款成功后微信会通知，系统自动记账并收回权益。"
}

func (*weChatXPay) ReportsChannelRefunds() {}

func (*weChatXPay) MinUnitAmountCents(scene, _ string) int64 {
	if scene == WeChatXPayIOS {
		return weChatXPayMinIOSUnitCents
	}
	return 0
}

// ResolveScene 只接受小程序端，场景按客户端系统（X-Client-OS）选，渠道应用是小程序的 AppID。沙箱没有 iOS（Apple 支付没有
// 沙箱）。
func (c *weChatXPay) ResolveScene(client domain.ClientContext, scene string) (string, string, error) {
	if c.client == nil || client.Platform != "wechat-miniprogram" {
		return "", "", domain.ErrPaymentSceneUnavailable
	}
	if scene == "" {
		scene = WeChatXPayOther
		if client.OS == "ios" {
			scene = WeChatXPayIOS
		}
	}
	if !slices.Contains(weChatXPayScenes, scene) || scene == WeChatXPayIOS && c.client.Sandbox() {
		return "", "", domain.ErrPaymentSceneUnavailable
	}
	return scene, c.mini.AppID(), nil
}

// CreatePayment 用客户端的 wx.login code 换出 openid 和 session_key，核对 openid 是这个用户在本小程序下的，再生成
// wx.requestVirtualPayment 的参数（session_key 只用来签这一次，不保存）。outTradeNo 只能用一次，所以参数的有效期就是订单的
// 有效期，同一个 Idempotency-Key 的重放返回同一份参数。
func (c *weChatXPay) CreatePayment(ctx context.Context, req domain.PaymentRequest) (*domain.Invocation, error) {
	if req.ChannelApp != c.mini.AppID() {
		return nil, fmt.Errorf("wechatxpay: order %s was placed for mini program %s, configured %s", req.OrderNumber, req.ChannelApp, c.mini.AppID())
	}
	productID := req.ExternalRef[WeChatXPayProductRefKey]
	if productID == "" || req.Quantity < 1 {
		return nil, fmt.Errorf("wechatxpay: order %s has no product id or quantity", req.OrderNumber)
	}
	s, err := c.mini.Session(ctx, req.PayerCredential)
	if errors.Is(err, oauth.ErrMissingCredential) || errors.Is(err, oauth.ErrCodeRejected) {
		return nil, fmt.Errorf("%w: %v", domain.ErrPayerIdentityRequired, err)
	}
	if err != nil {
		return nil, err
	}
	openID, err := c.openIDs.WeChatOpenID(ctx, req.UserID, c.mini.AppID())
	if err != nil {
		return nil, err
	}
	if openID == "" || openID != s.OpenID {
		return nil, fmt.Errorf("%w: wx.login is not of the signed-in user", domain.ErrPayerIdentityRequired)
	}
	inv, err := c.client.Invoke(wechatxpay.Purchase{
		ProductID: productID, Quantity: req.Quantity, GoodsPrice: req.ListAmountCents / req.Quantity,
		SellingPrice: req.AmountCents / req.Quantity, OutTradeNo: req.OrderNumber, Attach: req.OrderID,
	}, s.SessionKey)
	if err != nil {
		return nil, err
	}
	return &domain.Invocation{
		Payload:   map[string]any{"mode": inv.Mode, "signData": inv.SignData, "paySig": inv.PaySig, "signature": inv.Signature},
		ExpiresAt: req.ExpiresAt, Payer: s.OpenID, Sandbox: c.client.Sandbox(),
	}, nil
}

// order 查渠道里的订单。订单的环境与本部署不一致（不该出现）时报错，不猜。
func (c *weChatXPay) order(ctx context.Context, q domain.PaymentQuery) (*wechatxpay.Order, error) {
	if q.Sandbox != c.client.Sandbox() {
		return nil, fmt.Errorf("wechatxpay: order %s was placed with sandbox=%v, this deployment uses sandbox=%v", q.OrderNumber, q.Sandbox, c.client.Sandbox())
	}
	return c.client.QueryOrder(ctx, q.Payer, q.OrderNumber)
}

// QueryPayment 查单。没有付款人的订单从没生成过调起参数（预下单在换 openid 之前或当时失败），用户付不了，按渠道里没有
// 处理，不去查。交易号一律用 wx_order_id。
func (c *weChatXPay) QueryPayment(ctx context.Context, q domain.PaymentQuery) (domain.PaymentStatus, error) {
	if q.Payer == "" {
		return domain.PaymentStatus{State: domain.PaymentNotFound}, nil
	}
	o, err := c.order(ctx, q)
	if err != nil {
		return domain.PaymentStatus{}, err
	}
	switch {
	case o.Paid():
		return domain.PaymentStatus{State: domain.PaymentPaid, Result: &domain.PaymentResult{
			ChannelApp: c.mini.AppID(), ChannelTxnID: o.WxOrderID, AmountCents: o.PaidFee, Currency: "CNY", PaidAt: time.Unix(o.PaidTime, 0),
		}}, nil
	case o.Status == wechatxpay.StatusClosed:
		return domain.PaymentStatus{State: domain.PaymentClosed}, nil
	case o.Unpaid():
		return domain.PaymentStatus{State: domain.PaymentPending}, nil
	}
	return domain.PaymentStatus{}, fmt.Errorf("wechatxpay: order %s has unknown status %d", q.OrderNumber, o.Status)
}

// ConfirmDelivery 查单，只在渠道不再等待发货时返回 nil：待发货（2）时调"通知已发货"；已发货（4）、已转入退款或之后的状态
// （5、7–10）直接返回 nil。发货中（3）还没有结果，返回错误留给下一轮再查；没支付、状态不认识的也报错。
func (c *weChatXPay) ConfirmDelivery(ctx context.Context, q domain.PaymentQuery) error {
	o, err := c.order(ctx, q)
	if err != nil {
		return err
	}
	switch o.Status {
	case wechatxpay.StatusPaid:
		return c.client.NotifyProvideGoods(ctx, q.OrderNumber)
	case wechatxpay.StatusProviding:
		return fmt.Errorf("wechatxpay: order %s is still being delivered at the channel", q.OrderNumber)
	}
	if !o.Paid() {
		return fmt.Errorf("wechatxpay: order %s is not paid (status %d)", q.OrderNumber, o.Status)
	}
	return nil
}

// ParseNotification 校验并解密一条推送（只接受安全模式 + JSON，AppID 必须是本小程序），按事件归一化：
//   - 发货推送：信号，当场入账、发放了才应答成功；推送的环境必须与本部署一致；
//   - 退款推送：结果，按渠道退款单号记账（我方不发起退款，退款都在小程序后台或 Apple 发生）；
//   - iOS 退款问询：直接作答；
//   - 其它事件：不处理。
func (c *weChatXPay) ParseNotification(_ context.Context, raw domain.RawNotification) (*domain.Notification, error) {
	plain, err := c.push.Decrypt(raw.Query, raw.Body)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrNotificationInvalid, err)
	}
	ev, err := wechatxpay.ParseEvent(plain)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrNotificationInvalid, err)
	}
	switch ev.Event {
	case wechatxpay.EventGoodsDeliver:
		if ev.OutTradeNo == "" {
			return nil, fmt.Errorf("%w: goods deliver notification without OutTradeNo", domain.ErrNotificationInvalid)
		}
		if env := (wechatxpay.Config{Sandbox: c.client.Sandbox()}).Env(); ev.Env != env {
			return nil, fmt.Errorf("%w: notification for env %d, this deployment uses %d", domain.ErrNotificationInvalid, ev.Env, env)
		}
		return &domain.Notification{Kind: domain.NotificationSignal, NotificationID: "deliver:" + ev.OutTradeNo, OrderNumber: ev.OutTradeNo}, nil
	case wechatxpay.EventRefund:
		return refundNotification(ev)
	case wechatxpay.EventIOSRefundInquiry:
		answer, err := json.Marshal(iosRefundAnswer)
		if err != nil {
			return nil, err
		}
		return &domain.Notification{Kind: domain.NotificationAnswered, NotificationID: "ios_refund_query:" + ev.PayOrderID, Answer: answer}, nil
	}
	return &domain.Notification{Kind: domain.NotificationIgnored, NotificationID: "ignored:" + ev.Event}, nil
}

// iosRefundAnswer 是 iOS 退款问询的答复：建议退款，退款后权益随退款推送收回。换策略只改这里。
var iosRefundAnswer = wechatxpay.IOSRefundAnswer{ResultCode: 0, ResultInfo: "建议退款", Evidence: "退款后权益随即收回"}

func refundNotification(ev wechatxpay.Event) (*domain.Notification, error) {
	if ev.WxRefundID == "" || ev.MchOrderID == "" {
		return nil, fmt.Errorf("%w: refund notification without WxRefundId or MchOrderId", domain.ErrNotificationInvalid)
	}
	r := &domain.ChannelRefund{State: domain.ChannelRefundSucceeded, ChannelRefundID: ev.WxRefundID, AmountCents: ev.RefundFee}
	if ev.RetCode != 0 {
		r.State, r.Reason = domain.ChannelRefundFailed, fmt.Sprintf("%d %s", ev.RetCode, ev.RetMsg)
	} else if ev.RefundSuccTimestamp > 0 {
		at := time.Unix(ev.RefundSuccTimestamp, 0)
		r.SucceededAt = &at
	}
	return &domain.Notification{
		NotificationID: "refund:" + ev.WxRefundID + ":" + strconv.Itoa(ev.RetCode), OrderNumber: ev.MchOrderID,
		RefundNumber: ev.MchRefundID, Refund: r,
	}, nil
}

// replyBody 是 xpay_* 推送的应答明文：ErrCode 为 0 表示成功，非 0 时微信重推。
type replyBody struct {
	ErrCode int    `json:"ErrCode"`
	ErrMsg  string `json:"ErrMsg"`
}

// Reply 始终是 HTTP 200（微信只认 200 为送达）：不处理的事件回 success；其余加密应答（回填请求的 nonce）——成功回
// ErrCode 0，问询回答复，失败回 ErrCode 1，微信重推。加密失败时回 fail（格式不对，微信同样按失败重推），绝不回成功。
func (c *weChatXPay) Reply(raw domain.RawNotification, n *domain.Notification, ok bool) domain.NotificationAck {
	if ok && n != nil && n.Kind == domain.NotificationIgnored {
		return domain.NotificationAck{Status: http.StatusOK, ContentType: "text/plain", Body: []byte("success")}
	}
	var plain []byte
	var err error
	switch {
	case ok && n != nil && n.Kind == domain.NotificationAnswered:
		plain = n.Answer
	case ok:
		plain, err = json.Marshal(replyBody{ErrCode: 0, ErrMsg: "success"})
	default:
		plain, err = json.Marshal(replyBody{ErrCode: 1, ErrMsg: "retry later"})
	}
	if err == nil {
		var body []byte
		if body, err = c.push.EncryptReply(plain, raw.Query.Get("nonce"), c.clock().Unix()); err == nil {
			return domain.NotificationAck{Status: http.StatusOK, ContentType: "application/json", Body: body}
		}
	}
	return domain.NotificationAck{Status: http.StatusOK, ContentType: "text/plain", Body: []byte("fail")}
}

// VerifyEndpoint 处理小程序后台提交推送配置时的 GET 校验。
func (c *weChatXPay) VerifyEndpoint(raw domain.RawNotification) (domain.NotificationAck, error) {
	echo, err := c.push.VerifyURL(raw.Query)
	if err != nil {
		return domain.NotificationAck{}, fmt.Errorf("%w: %v", domain.ErrNotificationInvalid, err)
	}
	return domain.NotificationAck{Status: http.StatusOK, ContentType: "text/plain", Body: []byte(echo)}, nil
}
