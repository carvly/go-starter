package channel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"
	"unicode/utf8"

	"app.local/internal/config"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/crypto"
	"app.local/internal/platform/payment/wechatpay"
)

// 微信支付的支付场景（PaymentRequest.Scene），每个场景用自己的 appid（WECHATPAY_APP_IDS）。
const (
	// WeChatPayNative 是电脑网页扫码，返回 code_url。
	WeChatPayNative = "native"
	// WeChatPayH5 是手机浏览器，返回 h5_url（5 分钟有效）。
	WeChatPayH5 = "h5"
	// WeChatPayJSAPI 是微信内打开的网页，appid 是服务号，要用户在服务号下的 openid。
	WeChatPayJSAPI = "jsapi"
	// WeChatPayApp 是 App 支付，appid 是开放平台的移动应用。
	WeChatPayApp = "app"
)

var weChatPayScenes = []string{WeChatPayNative, WeChatPayH5, WeChatPayJSAPI, WeChatPayApp}

// weChatPayEnvScene 是各支付环境用的场景：H5 只能在微信外的手机浏览器用，微信内要用 JSAPI；PC 微信能否调起 JSAPI 官方
// 没有写明，按电脑网页扫码；小程序 web-view 里不能发起支付。鸿蒙 App 用鸿蒙 OpenSDK 的 APP 支付，与其它系统共用移动应用的 appid。
var weChatPayEnvScene = map[domain.PaymentEnv]string{
	domain.EnvDesktopWeb:       WeChatPayNative,
	domain.EnvWeChatDesktopWeb: WeChatPayNative,
	domain.EnvMobileWeb:        WeChatPayH5,
	domain.EnvWeChatMobileWeb:  WeChatPayJSAPI,
	domain.EnvAndroidApp:       WeChatPayApp,
	domain.EnvHarmonyOSApp:     WeChatPayApp,
}

// WeChatPayConfig 是微信支付（APIv3 直连商户）的配置，按外部系统命名。
type WeChatPayConfig struct {
	MchID string
	// APIv3Key 是解密通知用的 APIv3 密钥（32 字节）。
	APIv3Key string
	// PrivateKey 是商户 API 私钥：base64 的 PKCS#8 DER（apiclient_key.pem 去掉首尾两行）；CertSerial 是商户 API 证书序列号。
	PrivateKey string
	CertSerial string
	// PublicKeyID、PublicKey 是微信支付公钥：base64 的 PKIX DER（公钥文件去掉首尾两行）。
	PublicKeyID string
	PublicKey   string
	// AppIDs 是各支付场景用的 appid，"场景:appid"；只列出的场景可用。
	AppIDs map[string]string
	// NotifyURL 是支付通知地址，指向本服务的 /v1/billing/notify/wechatpay。
	NotifyURL string
	// BaseURL 为空时用微信支付的主域名；主域名不可用时可以切到备用域名 https://api2.mch.weixin.qq.com，测试换成假服务器。
	BaseURL string
}

// WeChatPayName 是微信支付的渠道编码。
const WeChatPayName = "wechatpay"

// weChatPayEnv 是微信支付的环境变量，见 envVar。
var weChatPayEnv = []envVar[WeChatPayConfig]{
	{"WECHATPAY_MCH_ID", func(c *WeChatPayConfig) any { return &c.MchID }, false},
	{"WECHATPAY_API_V3_KEY", func(c *WeChatPayConfig) any { return &c.APIv3Key }, true},
	{"WECHATPAY_PRIVATE_KEY", func(c *WeChatPayConfig) any { return &c.PrivateKey }, true},
	{"WECHATPAY_CERT_SERIAL", func(c *WeChatPayConfig) any { return &c.CertSerial }, false},
	{"WECHATPAY_PUBLIC_KEY_ID", func(c *WeChatPayConfig) any { return &c.PublicKeyID }, false},
	{"WECHATPAY_PUBLIC_KEY", func(c *WeChatPayConfig) any { return &c.PublicKey }, false},
	{"WECHATPAY_APP_IDS", func(c *WeChatPayConfig) any { return &c.AppIDs }, false},
	{"WECHATPAY_NOTIFY_URL", func(c *WeChatPayConfig) any { return &c.NotifyURL }, false},
	{"WECHATPAY_BASE_URL", func(c *WeChatPayConfig) any { return &c.BaseURL }, false},
}

// WeChatPay 是微信支付渠道的定义。
type WeChatPay struct{}

func (WeChatPay) Name() string { return WeChatPayName }

func (WeChatPay) EnvVars() []string { return envNames(weChatPayEnv) }

// Load 读 WECHATPAY_* 环境变量：全部没配时渠道不启用，配了任何一项就要求全部配齐。
func (d WeChatPay) Load(src *config.Source) (Settings, error) {
	var cfg WeChatPayConfig
	if err := loadEnv(src, weChatPayEnv, &cfg); err != nil {
		return Settings{}, err
	}
	return d.Settings(cfg)
}

// Settings 校验配置并给出构造函数；Load 和测试共用。
func (d WeChatPay) Settings(cfg WeChatPayConfig) (Settings, error) {
	redacted, anySet := redactEnv(weChatPayEnv, &cfg)
	if !anySet {
		return Settings{Redacted: redacted, New: func(Deps) domain.Channel { return &weChatPay{} }}, nil
	}
	pc, err := weChatPayProtocol(cfg)
	if err != nil {
		return Settings{}, err
	}
	if len(cfg.AppIDs) == 0 {
		return Settings{}, errors.New("WECHATPAY_APP_IDS must list at least one scene, e.g. native:wx123")
	}
	for scene := range cfg.AppIDs {
		if !slices.Contains(weChatPayScenes, scene) {
			return Settings{}, fmt.Errorf("WECHATPAY_APP_IDS: unknown scene %q (known: %v)", scene, weChatPayScenes)
		}
	}
	if !httpsURL(cfg.NotifyURL) {
		return Settings{}, errors.New("WECHATPAY_NOTIFY_URL must be an https URL without query, pointing at /v1/billing/notify/wechatpay")
	}
	return Settings{Enabled: true, Redacted: redacted, New: func(deps Deps) domain.Channel {
		pc.Metrics = deps.HTTPClientMetrics
		client, err := wechatpay.New(pc)
		if err != nil {
			panic("billing: wechatpay config passed Settings but does not build: " + err.Error())
		}
		return &weChatPay{client: client, cfg: cfg, openIDs: deps.WeChatOpenIDs}
	}}, nil
}

// weChatPayProtocol 解析并校验协议层的配置（密钥、地址）；客户端在 Settings.New 里带上运行期依赖构造。
func weChatPayProtocol(cfg WeChatPayConfig) (wechatpay.Config, error) {
	c := wechatpay.Config{MchID: cfg.MchID, APIv3Key: cfg.APIv3Key, CertSerial: cfg.CertSerial, PublicKeyID: cfg.PublicKeyID, BaseURL: cfg.BaseURL}
	var err error
	if cfg.PrivateKey != "" {
		if c.PrivateKey, err = crypto.ParseRSAPrivateKey(cfg.PrivateKey); err != nil {
			return wechatpay.Config{}, fmt.Errorf("WECHATPAY_PRIVATE_KEY: %w", err)
		}
	}
	if cfg.PublicKey != "" {
		if c.PublicKey, err = crypto.ParseRSAPublicKey(cfg.PublicKey); err != nil {
			return wechatpay.Config{}, fmt.Errorf("WECHATPAY_PUBLIC_KEY: %w", err)
		}
	}
	if err := c.Validate(); err != nil {
		return wechatpay.Config{}, fmt.Errorf("WECHATPAY_*: %w", err)
	}
	if _, err := wechatpay.New(c); err != nil {
		return wechatpay.Config{}, fmt.Errorf("WECHATPAY_BASE_URL: %w", err)
	}
	return c, nil
}

// weChatPay 实现 Checkout、Closer、Refunder、NotificationParser。没启用时 client 为 nil，只登记不调用。
type weChatPay struct {
	client  *wechatpay.Client
	cfg     WeChatPayConfig
	openIDs WeChatOpenIDs
	// now 为 nil 时用 time.Now，测试用它固定时钟。
	now func() time.Time
}

var (
	_ domain.Checkout           = (*weChatPay)(nil)
	_ domain.Closer             = (*weChatPay)(nil)
	_ domain.Refunder           = (*weChatPay)(nil)
	_ domain.NotificationParser = (*weChatPay)(nil)
)

func (c *weChatPay) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// 调起参数的有效期：h5_url 5 分钟，prepay_id、code_url 2 小时；存下的有效期再扣掉 invocationMargin，留出客户端调起的时间。
const (
	h5URLTTL         = 5 * time.Minute
	prepayTTL        = 2 * time.Hour
	invocationMargin = time.Minute
	// minPayWindow 是预下单时离订单过期至少还要多久：time_expire 不能早于下单后 1 分钟。
	minPayWindow = time.Minute
)

func (*weChatPay) Name() string  { return WeChatPayName }
func (*weChatPay) Title() string { return "微信支付" }

// maxDescriptionBytes 是商品描述的上限（显示在用户账单里）。
const maxDescriptionBytes = 127

func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// Currencies：微信支付（直连商户）只收人民币。
func (WeChatPay) Currencies() []string { return []string{"CNY"} }

// ResolveScene 返回支付环境用的场景和它在 WECHATPAY_APP_IDS 里的 appid（记在订单上）；场景没有配 appid 时不可用。
func (c *weChatPay) ResolveScene(env domain.PaymentEnv) (string, string, error) {
	scene, ok := weChatPayEnvScene[env]
	if !ok {
		return "", "", domain.ErrPaymentSceneUnavailable
	}
	appID, ok := c.cfg.AppIDs[scene]
	if !ok {
		return "", "", domain.ErrPaymentSceneUnavailable
	}
	return scene, appID, nil
}

// CreatePayment 按订单上的场景下单，返回给客户端调起支付的参数，都带 scene 字段：native 返回 code_url，h5 返回 h5_url，
// jsapi 返回 WeixinJSBridge 的参数，app 返回 OpenSDK PayReq 的参数。调起参数过期后用同样的参数再下一次单，微信支付
// 返回新的参数（订单没到 time_expire 时允许）；参数和第一次不一致（OUT_TRADE_NO_USED）或订单已关闭时返回
// ErrPaymentWindowClosed。
func (c *weChatPay) CreatePayment(ctx context.Context, req domain.PaymentRequest) (*domain.Invocation, error) {
	// 用订单上记的 appid：重新预下单时参数要与第一次相同，配置里的 appid 后来改了也不影响。
	appID := req.ChannelApp
	if appID == "" {
		return nil, fmt.Errorf("wechatpay: order %s has no appid", req.OrderNumber)
	}
	now := c.clock()
	if req.ExpiresAt.Sub(now) < minPayWindow {
		return nil, fmt.Errorf("%w: order %s expires within %s", domain.ErrPaymentWindowClosed, req.OrderNumber, minPayWindow)
	}
	p := wechatpay.Prepay{
		AppID: appID, Description: truncateUTF8(req.Title, maxDescriptionBytes), OutTradeNo: req.OrderNumber,
		TimeExpire: req.ExpiresAt, NotifyURL: c.cfg.NotifyURL, Total: req.AmountCents,
	}
	params, ttl, err := c.prepay(ctx, req, appID, p)
	if errors.Is(err, wechatpay.ErrOutTradeNoUsed) || errors.Is(err, wechatpay.ErrOrderClosed) {
		return nil, fmt.Errorf("%w: %v", domain.ErrPaymentWindowClosed, err)
	}
	if err != nil {
		return nil, err
	}
	payload, err := invocationPayload(req.Scene, params)
	if err != nil {
		return nil, err
	}
	return &domain.Invocation{Payload: payload, ExpiresAt: now.Add(ttl - invocationMargin)}, nil
}

// invocationPayload 把协议层的调起参数（字段名只在 wechatpay 包里定义一次）转成给客户端的 JSON 对象，再加上 scene。
func invocationPayload(scene string, params any) (map[string]any, error) {
	data, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("wechatpay: encode invocation: %w", err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("wechatpay: encode invocation: %w", err)
	}
	out["scene"] = scene
	return out, nil
}

// prepay 按场景下单，返回调起参数（协议层的结构体）和它们从现在起的有效期。
func (c *weChatPay) prepay(ctx context.Context, req domain.PaymentRequest, appID string, p wechatpay.Prepay) (any, time.Duration, error) {
	switch req.Scene {
	case WeChatPayNative:
		codeURL, err := c.client.PrepayNative(ctx, p)
		return wechatpay.NativeParams{CodeURL: codeURL}, prepayTTL, err
	case WeChatPayH5:
		if req.ClientIP == "" {
			return nil, 0, errors.New("wechatpay: h5 requires the client ip")
		}
		p.ClientIP = req.ClientIP
		h5URL, err := c.client.PrepayH5(ctx, p)
		return wechatpay.H5Params{H5URL: h5URL}, h5URLTTL, err
	case WeChatPayJSAPI:
		openID, err := c.openIDs.WeChatOpenID(ctx, req.UserID, appID)
		if err != nil {
			return nil, 0, fmt.Errorf("wechatpay: look up openid: %w", err)
		}
		if openID == "" {
			return nil, 0, domain.ErrPayerIdentityRequired
		}
		p.OpenID = openID
		prepayID, err := c.client.PrepayJSAPI(ctx, p)
		if err != nil {
			return nil, 0, err
		}
		params, err := c.client.JSAPIParams(appID, prepayID)
		return params, prepayTTL, err
	default: // WeChatPayApp
		prepayID, err := c.client.PrepayApp(ctx, p)
		if err != nil {
			return nil, 0, err
		}
		params, err := c.client.AppParams(appID, prepayID)
		return params, prepayTTL, err
	}
}

// payment 把支付过的交易归一化；金额用订单金额（total），用户实付扣除了代金券，不用于和订单比对。
func (c *weChatPay) payment(tx *wechatpay.Transaction) (*domain.PaymentResult, error) {
	if !tx.Paid() {
		return nil, nil
	}
	paidAt, err := tx.PaidAt()
	if err != nil {
		return nil, err
	}
	return &domain.PaymentResult{ChannelApp: tx.AppID, ChannelTxnID: tx.TransactionID, AmountCents: tx.Amount.Total,
		Currency: tx.Amount.Currency, PaidAt: paidAt}, nil
}

func (c *weChatPay) QueryPayment(ctx context.Context, q domain.PaymentQuery) (domain.PaymentStatus, error) {
	tx, err := c.client.QueryByOutTradeNo(ctx, q.OrderNumber)
	if errors.Is(err, wechatpay.ErrOrderNotExist) {
		return domain.PaymentStatus{State: domain.PaymentNotFound}, nil
	}
	if err != nil {
		return domain.PaymentStatus{}, err
	}
	switch {
	case tx.Paid():
		r, err := c.payment(tx)
		return domain.PaymentStatus{State: domain.PaymentPaid, Result: r}, err
	case tx.TradeState == wechatpay.TradeStateClosed:
		return domain.PaymentStatus{State: domain.PaymentClosed}, nil
	}
	// NOTPAY；REVOKED、USERPAYING、PAYERROR 只有付款码支付会返回，按待支付处理（可以关单）。
	return domain.PaymentStatus{State: domain.PaymentPending}, nil
}

// ClosePayment 关单，调用方已经查过单、确认待支付。关单接口对已支付的订单没有约定的错误码，查单和关单之间用户付了款时
// 返回的错误交给下一轮关单扫描，它会先查单、查到已支付就入账。
func (c *weChatPay) ClosePayment(ctx context.Context, q domain.PaymentQuery) error {
	return c.client.Close(ctx, q.OrderNumber)
}

// maxRefundReasonBytes 是退款原因的上限（出现在用户收到的退款消息里）。
const maxRefundReasonBytes = 80

// CreateRefund 申请退款，结果通知发到支付通知的同一个地址。微信支付明确拒绝时按官方建议先查一次退款单：查到说明这个
// 退款单号之前已经受理（如重试时），以查到的状态为准；查不到才是失败。
func (c *weChatPay) CreateRefund(ctx context.Context, req domain.RefundRequest) (domain.ChannelRefund, error) {
	if req.Currency != "CNY" {
		return domain.ChannelRefund{}, fmt.Errorf("wechatpay: refund %s in %s, only CNY is supported", req.RefundNumber, req.Currency)
	}
	r, err := c.client.CreateRefund(ctx, wechatpay.RefundApply{
		OutTradeNo: req.OrderNumber, OutRefundNo: req.RefundNumber, Reason: truncateUTF8(req.Reason, maxRefundReasonBytes),
		NotifyURL: c.cfg.NotifyURL, Refund: req.AmountCents, Total: req.TotalCents,
	})
	if blocked := errors.Is(err, wechatpay.ErrBalanceInsufficient); blocked || errors.Is(err, wechatpay.ErrRefundRejected) {
		existing, qerr := c.QueryRefund(ctx, domain.RefundQuery{RefundNumber: req.RefundNumber, OrderNumber: req.OrderNumber})
		if qerr != nil || existing.State != domain.ChannelRefundNotFound {
			return existing, qerr
		}
		reason := err.Error()
		if apiErr, ok := errors.AsType[*wechatpay.APIError](err); ok {
			reason = apiErr.Code + " " + apiErr.Message
		}
		state := domain.ChannelRefundFailed
		if blocked {
			state = domain.ChannelRefundBlocked
		}
		return domain.ChannelRefund{State: state, Reason: reason}, nil
	}
	if err != nil {
		return domain.ChannelRefund{}, err
	}
	return weChatPayRefund(r)
}

// QueryRefund 按商户退款单号查询退款。
func (c *weChatPay) QueryRefund(ctx context.Context, q domain.RefundQuery) (domain.ChannelRefund, error) {
	r, err := c.client.QueryRefund(ctx, q.RefundNumber)
	if errors.Is(err, wechatpay.ErrResourceNotExists) {
		return domain.ChannelRefund{State: domain.ChannelRefundNotFound}, nil
	}
	if err != nil {
		return domain.ChannelRefund{}, err
	}
	return weChatPayRefund(r)
}

// weChatPayRefund 把微信支付的退款归一化；金额是这笔退款的（amount.refund）。
func weChatPayRefund(r *wechatpay.Refund) (domain.ChannelRefund, error) {
	out := domain.ChannelRefund{ChannelRefundID: r.RefundID, AmountCents: r.Amount.Refund}
	switch r.State() {
	case wechatpay.RefundSuccess:
		at, err := r.SucceededAt()
		if err != nil {
			return domain.ChannelRefund{}, err
		}
		out.State, out.SucceededAt = domain.ChannelRefundSucceeded, &at
	case wechatpay.RefundProcessing:
		out.State = domain.ChannelRefundProcessing
	case wechatpay.RefundClosed:
		out.State, out.Reason = domain.ChannelRefundFailed, "微信支付关闭了这笔退款"
	case wechatpay.RefundAbnormal:
		out.State = domain.ChannelRefundAbnormal
		out.Reason = "退款到 " + r.UserReceivedAccount + " 失败（如银行卡已作废或冻结），需在微信支付商户平台处理"
	default:
		return domain.ChannelRefund{}, fmt.Errorf("wechatpay: refund %s has unknown status %q", r.OutRefundNo, r.State())
	}
	return out, nil
}

// ParseNotification 验签、解密支付通知和退款通知；商户号与配置不一致按验签失败处理。appid 不在这里核对：它随支付结果交给
// ConfirmPayment，与订单上记的比对（配置里删掉的 appid 下的单照常入账）。退款通知带上退款单号和退款状态；其它通知只带
// 通知 ID。
func (c *weChatPay) ParseNotification(_ context.Context, raw domain.RawNotification) (*domain.Notification, error) {
	n, err := c.client.ParseNotification(raw.Header, raw.Body)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrNotificationInvalid, err)
	}
	out := &domain.Notification{NotificationID: n.ID}
	if wechatpay.IsRefundEvent(n.EventType) {
		return c.refundNotification(n, out)
	}
	if n.EventType != wechatpay.EventTransactionSuccess {
		return out, nil
	}
	tx, err := c.client.DecryptTransaction(n)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrNotificationInvalid, err)
	}
	if tx.MchID != c.cfg.MchID {
		return nil, fmt.Errorf("%w: notification %s is for merchant %s", domain.ErrNotificationInvalid, n.ID, tx.MchID)
	}
	out.OrderNumber = tx.OutTradeNo
	if out.Payment, err = c.payment(tx); err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrNotificationInvalid, err)
	}
	return out, nil
}

// refundNotification 解密退款通知，带上通知里的退款状态（以 refund_status 为准，不看 event_type）。
func (c *weChatPay) refundNotification(n *wechatpay.Notification, out *domain.Notification) (*domain.Notification, error) {
	r, err := c.client.DecryptRefund(n)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrNotificationInvalid, err)
	}
	if r.MchID != c.cfg.MchID {
		return nil, fmt.Errorf("%w: notification %s is for merchant %s", domain.ErrNotificationInvalid, n.ID, r.MchID)
	}
	refund, err := weChatPayRefund(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrNotificationInvalid, err)
	}
	out.OrderNumber, out.RefundNumber, out.Refund = r.OutTradeNo, r.OutRefundNo, &refund
	return out, nil
}

// Ack：接受时 204 无应答体；否则 500 和 {"code":"FAIL"}，微信支付会重发。
func (*weChatPay) Reply(_ domain.RawNotification, _ *domain.Notification, ok bool) domain.NotificationAck {
	if ok {
		return domain.NotificationAck{Status: http.StatusNoContent}
	}
	return domain.NotificationAck{Status: http.StatusInternalServerError, ContentType: "application/json",
		Body: []byte(`{"code":"FAIL","message":"处理失败，请重发"}`)}
}
