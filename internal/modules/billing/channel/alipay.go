package channel

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"app.local/internal/config"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/crypto"
	"app.local/internal/platform/payment/alipay"
)

// AlipayName 是支付宝的渠道编码。
const AlipayName = "alipay"

// 支付宝的支付场景（PaymentRequest.Scene），共用一个应用。
const (
	// AlipayPage 是电脑网站支付，返回收银台的跳转地址 url。
	AlipayPage = "page"
	// AlipayWap 是手机网站支付，返回跳转地址 url。
	AlipayWap = "wap"
	// AlipayApp 是 App 支付，返回给客户端 SDK 的 order_string。
	AlipayApp = "app"
)

var alipayScenes = []string{AlipayPage, AlipayWap, AlipayApp}

// alipayDefaultScene 是客户端没有声明场景时按端选的：web 是电脑网站支付，android 是 App 支付。其它端必须声明。
var alipayDefaultScene = map[string]string{"web": AlipayPage, "android": AlipayApp}

const (
	// alipayInvocationTTL 是跳转地址和 orderStr 存多久：它们只是本地签名、不请求支付宝，过期后同样的参数重新签一次即可，
	// 所以取一个保守的短值（支付宝对签名时间戳的容忍时长文档没写）。
	alipayInvocationTTL = 10 * time.Minute
	// time_expire 离现在至少多久：电脑网站、手机网站支付 1 分钟，App 支付 5 分钟。
	alipayMinPayWindow    = time.Minute
	alipayAppMinPayWindow = 5 * time.Minute
	// alipayMaxSubjectRunes 是订单标题的上限，alipayMaxRefundReasonRunes 是退款原因的上限。
	alipayMaxSubjectRunes      = 256
	alipayMaxRefundReasonRunes = 256
)

// AlipayConfig 是支付宝（开放平台老网关，公钥模式，RSA2）的配置，按外部系统命名。
type AlipayConfig struct {
	AppID string
	// PrivateKey 是应用私钥：base64 的 PKCS#8 或 PKCS#1 DER（开放平台密钥工具生成的内容，去掉首尾两行）。
	PrivateKey string
	// PublicKey 是支付宝公钥（不是应用公钥）：base64 的 PKIX DER。
	PublicKey string
	// SellerID 是收款商户的支付宝用户号（2088 开头的 PID），通知里的 seller_id 必须是它。
	SellerID string
	// Scenes 是开通了的支付场景（page、wap、app）。
	Scenes []string
	// NotifyURL 是异步通知地址，指向本服务的 /v1/billing/notify/alipay。
	NotifyURL string
	// ReturnURL 是电脑网站、手机网站支付完成或中途退出后跳回的页面，开通了 page 或 wap 时必填。
	ReturnURL string
	// Gateway 为空时用正式环境的网关，测试换成假网关。
	Gateway string
}

var alipayEnv = []envVar[AlipayConfig]{
	{"ALIPAY_APP_ID", func(c *AlipayConfig) any { return &c.AppID }, false},
	{"ALIPAY_PRIVATE_KEY", func(c *AlipayConfig) any { return &c.PrivateKey }, true},
	{"ALIPAY_PUBLIC_KEY", func(c *AlipayConfig) any { return &c.PublicKey }, false},
	{"ALIPAY_SELLER_ID", func(c *AlipayConfig) any { return &c.SellerID }, false},
	{"ALIPAY_SCENES", func(c *AlipayConfig) any { return &c.Scenes }, false},
	{"ALIPAY_NOTIFY_URL", func(c *AlipayConfig) any { return &c.NotifyURL }, false},
	{"ALIPAY_RETURN_URL", func(c *AlipayConfig) any { return &c.ReturnURL }, false},
	{"ALIPAY_GATEWAY", func(c *AlipayConfig) any { return &c.Gateway }, false},
}

// Alipay 是支付宝渠道的定义。
type Alipay struct{}

func (Alipay) Name() string { return AlipayName }

// Load 读 ALIPAY_* 环境变量：全部没配时渠道不启用，配了任何一项就要求配齐。
func (d Alipay) Load(src *config.Source) (Settings, error) {
	var cfg AlipayConfig
	if err := loadEnv(src, alipayEnv, &cfg); err != nil {
		return Settings{}, err
	}
	return d.Settings(cfg)
}

// Settings 校验配置并给出构造函数；Load 和测试共用。
func (d Alipay) Settings(cfg AlipayConfig) (Settings, error) {
	redacted, anySet := redactEnv(alipayEnv, &cfg)
	if !anySet {
		return Settings{Redacted: redacted, New: func(Deps) domain.Channel { return &alipayChannel{} }}, nil
	}
	c := alipay.Config{AppID: cfg.AppID, SellerID: cfg.SellerID, Gateway: cfg.Gateway}
	var err error
	if cfg.PrivateKey != "" {
		if c.PrivateKey, err = crypto.ParseRSAPrivateKey(cfg.PrivateKey); err != nil {
			return Settings{}, fmt.Errorf("ALIPAY_PRIVATE_KEY: %w", err)
		}
	}
	if cfg.PublicKey != "" {
		if c.AlipayPublicKey, err = crypto.ParseRSAPublicKey(cfg.PublicKey); err != nil {
			return Settings{}, fmt.Errorf("ALIPAY_PUBLIC_KEY: %w", err)
		}
	}
	if err := c.Validate(); err != nil {
		return Settings{}, fmt.Errorf("ALIPAY_*: %w", err)
	}
	if len(cfg.Scenes) == 0 {
		return Settings{}, errors.New("ALIPAY_SCENES must list at least one scene, e.g. page,wap,app")
	}
	for _, scene := range cfg.Scenes {
		if !slices.Contains(alipayScenes, scene) {
			return Settings{}, fmt.Errorf("ALIPAY_SCENES: unknown scene %q (known: %v)", scene, alipayScenes)
		}
	}
	if !httpsURL(cfg.NotifyURL) {
		return Settings{}, errors.New("ALIPAY_NOTIFY_URL must be an https URL without query, pointing at /v1/billing/notify/alipay")
	}
	if (slices.Contains(cfg.Scenes, AlipayPage) || slices.Contains(cfg.Scenes, AlipayWap)) && !httpsURL(cfg.ReturnURL) {
		return Settings{}, errors.New("ALIPAY_RETURN_URL must be an https URL without query when page or wap is enabled")
	}
	if _, err := alipay.New(c); err != nil {
		return Settings{}, fmt.Errorf("ALIPAY_GATEWAY: %w", err)
	}
	return Settings{Enabled: true, Redacted: redacted, New: func(deps Deps) domain.Channel {
		c.Metrics = deps.HTTPClientMetrics
		client, err := alipay.New(c)
		if err != nil {
			panic("billing: alipay config passed Settings but does not build: " + err.Error())
		}
		return &alipayChannel{client: client, cfg: cfg}
	}}, nil
}

func httpsURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.RawQuery == ""
}

// alipayChannel 实现 Checkout、FlexibleAmount、Closer、Refunder、NotificationParser。没启用时 client 为 nil，只登记不调用。
type alipayChannel struct {
	client *alipay.Client
	cfg    AlipayConfig
	// now 为 nil 时用 time.Now，测试用它固定时钟。
	now func() time.Time
}

var (
	_ domain.Checkout           = (*alipayChannel)(nil)
	_ domain.FlexibleAmount     = (*alipayChannel)(nil)
	_ domain.Closer             = (*alipayChannel)(nil)
	_ domain.Refunder           = (*alipayChannel)(nil)
	_ domain.NotificationParser = (*alipayChannel)(nil)
)

func (*alipayChannel) Name() string  { return AlipayName }
func (*alipayChannel) Title() string { return "支付宝" }

func (c *alipayChannel) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// Currencies：支付宝（国内）只收人民币。
func (*alipayChannel) Currencies() []string { return []string{"CNY"} }

// MinAmountCents：订单金额最少 0.01 元。
func (*alipayChannel) MinAmountCents(currency string) int64 {
	if currency == "CNY" {
		return 1
	}
	return 0
}

// ResolveScene 解析支付场景：没声明时按端选默认的，场景要在 ALIPAY_SCENES 里开通；应用是 ALIPAY_APP_ID（三种场景共用）。
func (c *alipayChannel) ResolveScene(client domain.ClientContext, scene string) (string, string, error) {
	if scene == "" {
		scene = alipayDefaultScene[client.Platform]
	}
	if !slices.Contains(c.cfg.Scenes, scene) {
		return "", "", domain.ErrPaymentSceneUnavailable
	}
	return scene, c.cfg.AppID, nil
}

// alipaySubject 是订单标题：去掉支付宝不允许的 / = &，截到上限。
func alipaySubject(title string) string {
	return truncateRunes(strings.NewReplacer("/", " ", "=", " ", "&", " ").Replace(title), alipayMaxSubjectRunes)
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// CreatePayment 按订单上的场景生成支付串，都带 scene 字段：page、wap 返回跳转地址 url，app 返回 order_string。只在本地
// 签名，不请求支付宝；同一个订单号、同样的参数可以重新生成，参数不一致时用户在收银台会看到交易信息被篡改的错误。
func (c *alipayChannel) CreatePayment(_ context.Context, req domain.PaymentRequest) (*domain.Invocation, error) {
	// 换了应用 ID 后的老订单：商户订单号按商户唯一，用新应用给老订单号重签会不会被关联回原交易，文档没写；按"渠道不再接受
	// 这个订单"处理，客户端拿到 order_expired、换 Key 重新下单。
	if req.ChannelApp != c.cfg.AppID {
		return nil, fmt.Errorf("%w: order %s was placed with app %q, configured %q", domain.ErrPaymentWindowClosed, req.OrderNumber, req.ChannelApp, c.cfg.AppID)
	}
	now := c.clock()
	minWindow := alipayMinPayWindow
	if req.Scene == AlipayApp {
		minWindow = alipayAppMinPayWindow
	}
	if req.ExpiresAt.Sub(now) < minWindow {
		return nil, fmt.Errorf("%w: order %s expires within %s", domain.ErrPaymentWindowClosed, req.OrderNumber, minWindow)
	}
	p := alipay.Pay{
		OutTradeNo: req.OrderNumber, TotalCents: req.AmountCents, Subject: alipaySubject(req.Title), TimeExpire: req.ExpiresAt,
		NotifyURL: c.cfg.NotifyURL, ReturnURL: c.cfg.ReturnURL, QuitURL: c.cfg.ReturnURL,
	}
	payload := map[string]any{"scene": req.Scene}
	switch req.Scene {
	case AlipayPage, AlipayWap:
		build := c.client.PagePayURL
		if req.Scene == AlipayWap {
			build = c.client.WapPayURL
		}
		u, err := build(p)
		if err != nil {
			return nil, err
		}
		payload["url"] = u
	case AlipayApp:
		p.ReturnURL, p.QuitURL = "", ""
		s, err := c.client.AppOrderString(p)
		if err != nil {
			return nil, err
		}
		payload["order_string"] = s
	default:
		return nil, fmt.Errorf("alipay: scene %q is not enabled", req.Scene)
	}
	return &domain.Invocation{Payload: payload, ExpiresAt: now.Add(alipayInvocationTTL)}, nil
}

// QueryPayment 查单：支付宝在用户输入支付密码后才创建交易，所以交易不存在（还没创单）按"渠道里没有这笔订单"处理。
func (c *alipayChannel) QueryPayment(ctx context.Context, q domain.PaymentQuery) (domain.PaymentStatus, error) {
	t, err := c.client.Query(ctx, q.OrderNumber)
	if errors.Is(err, alipay.ErrTradeNotExist) {
		return domain.PaymentStatus{State: domain.PaymentNotFound}, nil
	}
	if err != nil {
		return domain.PaymentStatus{}, err
	}
	switch {
	case alipay.Paid(t.TradeStatus):
		// 查单应答里没有 app_id：填发起查询的应用，这本身也是事实。
		r, err := c.payment(c.cfg.AppID, t.TradeNo, t.TotalAmount, t.SendPayDate)
		return domain.PaymentStatus{State: domain.PaymentPaid, Result: r}, err
	case t.TradeStatus == alipay.TradeClosed:
		// 未付款关闭，或全额退款后：本地 pending 的订单只会是前者。
		return domain.PaymentStatus{State: domain.PaymentClosed}, nil
	}
	return domain.PaymentStatus{State: domain.PaymentPending}, nil
}

// payment 把付款成功的交易归一化：appID 是支付宝确认的应用，入账时与订单上记的核对；金额用订单金额（total_amount），付款
// 时间按北京时间解析，没有时用现在。
func (c *alipayChannel) payment(appID, tradeNo, totalAmount, paidAt string) (*domain.PaymentResult, error) {
	cents, err := alipay.ParseAmount(totalAmount)
	if err != nil {
		return nil, err
	}
	at := c.clock()
	if paidAt != "" {
		if at, err = alipay.ParseTime(paidAt); err != nil {
			return nil, err
		}
	}
	return &domain.PaymentResult{ChannelApp: appID, ChannelTxnID: tradeNo, AmountCents: cents, Currency: "CNY", PaidAt: at}, nil
}

// ClosePayment 关单，调用方已经查过单、确认等待付款。
func (c *alipayChannel) ClosePayment(ctx context.Context, q domain.PaymentQuery) error {
	return c.client.Close(ctx, q.OrderNumber)
}

// CreateRefund 退款。支付宝的退款是同步的：fund_change 为 Y 即成功，金额就是这次发起的（应答里只有累计退款金额）；为 N 时
// （同一个请求号重试）以退款查询为准，查不到按处理中留给之后的查询。支付宝明确拒绝时先查一次：同一个请求号之前已经退成
// （如超时后重试时交易已全额退款关闭）以查到的为准，查不到才是失败。
func (c *alipayChannel) CreateRefund(ctx context.Context, req domain.RefundRequest) (domain.ChannelRefund, error) {
	if req.Currency != "CNY" {
		return domain.ChannelRefund{}, fmt.Errorf("alipay: refund %s in %s, only CNY is supported", req.RefundNumber, req.Currency)
	}
	q := domain.RefundQuery{RefundNumber: req.RefundNumber, OrderNumber: req.OrderNumber, ChannelApp: req.ChannelApp}
	r, err := c.client.Refund(ctx, alipay.RefundApply{OutTradeNo: req.OrderNumber, OutRequestNo: req.RefundNumber,
		Cents: req.AmountCents, Reason: truncateRunes(req.Reason, alipayMaxRefundReasonRunes)})
	if blocked := errors.Is(err, alipay.ErrBalanceInsufficient); blocked || errors.Is(err, alipay.ErrRefundRejected) {
		existing, qerr := c.QueryRefund(ctx, q)
		if qerr != nil || existing.State != domain.ChannelRefundNotFound {
			return existing, qerr
		}
		reason := err.Error()
		if apiErr, ok := errors.AsType[*alipay.APIError](err); ok {
			reason = apiErr.SubCode + " " + apiErr.SubMsg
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
	if !r.Refunded() {
		existing, err := c.QueryRefund(ctx, q)
		if err != nil || existing.State == domain.ChannelRefundSucceeded {
			return existing, err
		}
		return domain.ChannelRefund{State: domain.ChannelRefundProcessing}, nil
	}
	at, err := c.refundTime(r.GmtRefundPay)
	if err != nil {
		return domain.ChannelRefund{}, err
	}
	return domain.ChannelRefund{State: domain.ChannelRefundSucceeded, AmountCents: req.AmountCents, SucceededAt: &at}, nil
}

// QueryRefund 查询退款：只有 refund_status 为 REFUND_SUCCESS 才是成功；没有这个字段（支付宝没收到这个请求号，或退款
// 没成功）和交易不存在都按渠道里没有这笔退款处理。支付宝没有单独的退款单号，ChannelRefundID 为空。
func (c *alipayChannel) QueryRefund(ctx context.Context, q domain.RefundQuery) (domain.ChannelRefund, error) {
	r, err := c.client.QueryRefund(ctx, q.OrderNumber, q.RefundNumber)
	if errors.Is(err, alipay.ErrTradeNotExist) {
		return domain.ChannelRefund{State: domain.ChannelRefundNotFound}, nil
	}
	if err != nil {
		return domain.ChannelRefund{}, err
	}
	switch r.RefundStatus {
	case "":
		return domain.ChannelRefund{State: domain.ChannelRefundNotFound}, nil
	case alipay.RefundStatusSuccess:
	default:
		// 文档只列了 REFUND_SUCCESS；其它值（异步退款的处理中）留给之后的查询。
		return domain.ChannelRefund{State: domain.ChannelRefundProcessing}, nil
	}
	cents, err := alipay.ParseAmount(r.RefundAmount)
	if err != nil {
		return domain.ChannelRefund{}, err
	}
	at, err := c.refundTime(r.GmtRefundPay)
	if err != nil {
		return domain.ChannelRefund{}, err
	}
	return domain.ChannelRefund{State: domain.ChannelRefundSucceeded, AmountCents: cents, SucceededAt: &at}, nil
}

// refundTime 按北京时间解析退款时间，没有时用现在。
func (c *alipayChannel) refundTime(s string) (time.Time, error) {
	if s == "" {
		return c.clock(), nil
	}
	return alipay.ParseTime(s)
}

// ParseNotification 验签并解析异步通知（POST 表单）；app_id、seller_id 不是配置的应用和收款商户时按验签失败处理。只有
// TRADE_SUCCESS、TRADE_FINISHED 带支付结果，其它状态（手机网站、App 支付还会推 TRADE_CLOSED）只带通知 ID。
//
// 去重键是 notify_id:trade_status：同一条通知重试时两者都不变；不同状态的通知一定是不同的键，不依赖"notify_id 是否随
// 状态变化"（文档没写）。
//
// 退款后支付宝也会发这个通知（部分退款后状态仍是 TRADE_SUCCESS，全额退款后是 TRADE_CLOSED），带 out_biz_no（我方的退款
// 请求号）：归一化成退款通知，不带支付结果；通知里只有累计退款金额，没有这笔退款的状态，Refund 为 nil、由处理方查询。
// 去重键再加上 out_biz_no，和同一笔交易的付款通知、其它退款的通知都不会相同。
func (c *alipayChannel) ParseNotification(_ context.Context, raw domain.RawNotification) (*domain.Notification, error) {
	n, err := c.client.ParseNotification(raw.Body)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrNotificationInvalid, err)
	}
	out := &domain.Notification{NotificationID: n.NotifyID + ":" + n.TradeStatus, OrderNumber: n.OutTradeNo}
	if n.IsRefund() {
		out.NotificationID += ":" + n.OutBizNo
		out.RefundNumber = n.OutBizNo
		return out, nil
	}
	if !alipay.Paid(n.TradeStatus) {
		return out, nil
	}
	if out.Payment, err = c.payment(n.AppID, n.TradeNo, alipay.FormatAmount(n.TotalCents), n.GmtPayment); err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrNotificationInvalid, err)
	}
	return out, nil
}

// Ack：接受时返回 success，支付宝停止重发；否则返回 failure，支付宝按 4m、10m、10m、1h、2h、6h、15h 重发。
func (*alipayChannel) Ack(accepted bool) domain.NotificationAck {
	if accepted {
		return domain.NotificationAck{Status: http.StatusOK, ContentType: "text/plain; charset=utf-8", Body: []byte("success")}
	}
	return domain.NotificationAck{Status: http.StatusInternalServerError, ContentType: "text/plain; charset=utf-8", Body: []byte("failure")}
}
