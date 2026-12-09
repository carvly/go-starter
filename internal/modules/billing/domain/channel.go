package domain

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"time"
)

// Channel 是一个支付渠道。渠道按能力实现下面的接口（Checkout 等），流程按能力推导，不写 switch channel。
// 实现放在 billing 的渠道适配层，外部协议放在 internal/platform/payment/<渠道>。
type Channel interface {
	// Name 是渠道编码，如 wechatpay、alipay，写进上架项和订单。
	Name() string
	// Title 是给人看的渠道名，如“微信支付”，后台显示用。
	Title() string
}

// Checkout 是由我方发起支付的渠道（微信支付、支付宝等）：服务端预下单，客户端用返回的参数调起支付。
type Checkout interface {
	Channel
	// ResolveScene 返回这次下单用的支付场景和这个场景用的渠道应用（如微信 appid）：scene 为空时按端选默认的；渠道不支持、
	// 没有配置或这个端不能用时返回 ErrPaymentSceneUnavailable。没有场景之分的渠道返回空串。下单前调用，场景和应用都存在
	// 订单上：场景参与幂等比较，应用用于重新预下单和入账时核对。
	ResolveScene(client ClientContext, scene string) (resolved, app string, err error)
	// Currencies 是渠道能收的币种（ISO 4217，大写）；上架项的价格只能用这些币种，建上架项时校验。
	Currencies() []string
	// CreatePayment 在渠道预下单，返回给客户端调起支付的参数和它们的有效期。在事务外调用；订单还能支付、调起参数过期时
	// 会用同样的订单再调一次，渠道要给出新的参数。请求本身不合适（缺付款人身份、付款人凭据无效或不是这个用户的）时返回
	// ErrPayerIdentityRequired（原样返回给客户端）；离订单过期太近、或渠道不再接受这个订单号时返回 ErrPaymentWindowClosed；
	// 其它错误按渠道暂时不可用处理。
	CreatePayment(ctx context.Context, req PaymentRequest) (*Invocation, error)
	// QueryPayment 查单，返回渠道里这笔订单现在的状态。
	QueryPayment(ctx context.Context, q PaymentQuery) (PaymentStatus, error)
}

// Invocation 是给客户端调起支付的参数，连同预下单时确定、之后查单要用的订单事实。
type Invocation struct {
	Payload map[string]any
	// ExpiresAt 是渠道给出的参数本身的有效期（如微信 h5_url 5 分钟），已经扣掉余量；截到订单的有效期由 domain 负责，
	// 渠道不用管。
	ExpiresAt time.Time
	// Payer 是渠道核对过的付款人标识（如小程序的 openid），写进 Order.Payer；不需要的渠道为空。
	Payer string
	// Sandbox 是这笔支付走渠道的测试环境，写进 Order.Sandbox。
	Sandbox bool
}

// RefKey 是上架项要写的一个渠道商品标识（external_ref 的一个 key）。
type RefKey struct {
	Key string
	// Title、Hint 是后台表单里这个字段的名字和说明，由渠道给出（同一个 key 在不同渠道含义不同）。
	Title string
	Hint  string
}

// ProductRefs 是上架项要写渠道商品标识的渠道（Apple 的产品 ID、小程序虚拟支付的道具 ID）：返回 external_ref 里必须有的
// key。不实现的我方定价渠道上架项不写商品标识。
type ProductRefs interface {
	Channel
	ProductRefKeys() []RefKey
}

// RefundGuide 是不能由商户在后台发起退款（不实现 Refunder）的渠道给管理员的退款说明：到哪里退、退款后系统怎么处理。
type RefundGuide interface {
	Channel
	RefundGuide() string
}

// AmountFloor 是有最低支付金额的 Checkout 渠道（如小程序虚拟支付在 iOS 上走 Apple 支付，最低 1 元）：在建订单之前校验，
// 单价低于下限时下单返回 ErrPaymentAmountTooLow，不建一笔付不了的订单、不占优惠。
type AmountFloor interface {
	Checkout
	// MinUnitAmountCents 是这个场景、币种下实付单价的下限，没有下限时返回 0。
	MinUnitAmountCents(scene, currency string) int64
}

// DeliveryConfirmer 是要求商户确认发货的渠道（如小程序虚拟支付）：发放了权益的订单要向渠道确认，渠道才算交易完成。
type DeliveryConfirmer interface {
	Checkout
	// ConfirmDelivery 向渠道确认一笔订单已发货：先查渠道状态，只在待发货时确认，已确认过的直接返回 nil，重复调用安全。
	ConfirmDelivery(ctx context.Context, q PaymentQuery) error
}

// PaymentState 是渠道里一笔订单的状态。
type PaymentState string

const (
	// PaymentNotFound 是渠道里没有这笔订单（从没预下单成功）。
	PaymentNotFound PaymentState = "not_found"
	// PaymentPending 是已经下单、还没支付，可以关单。
	PaymentPending PaymentState = "pending"
	PaymentClosed  PaymentState = "closed"
	// PaymentPaid 是支付过（包括之后转入退款的），Result 是渠道确认的支付。
	PaymentPaid PaymentState = "paid"
)

// PaymentStatus 是查单的结果：State 为 PaymentPaid 时必须带 Result，其它状态不带。
type PaymentStatus struct {
	State  PaymentState
	Result *PaymentResult
}

// Closer 是能在渠道关单的渠道：关单后用户不能再付这笔订单。调用方先查单，只对渠道里待支付的订单调用。关单失败（包括
// 查单和关单之间用户付了款、渠道拒绝关单）时返回错误，留给下一轮关单扫描：它会先查单，查到已支付就入账。
type Closer interface {
	Channel
	ClosePayment(ctx context.Context, q PaymentQuery) error
}

// Refunder 是能由商户发起退款的渠道。退款单号由我方给出（RefundRequest.RefundNumber），渠道按它去重：同一个单号重复
// 发起只退一次，所以结果不确定（超时、网络错误）时用同一个单号重试或查询即可，不会重复退款。
type Refunder interface {
	Channel
	// CreateRefund 发起一笔退款，返回渠道受理后的状态。渠道明确拒绝、重试也不会成功（超过可退期限、订单状态不允许等）时
	// 返回 State 为 ChannelRefundFailed；暂时退不了（商户余额不足）时返回 ChannelRefundBlocked；两者都在 Reason 写明原因，
	// 不返回 error。返回 error 表示结果未知，调用方稍后用同一个单号重试或查询。
	CreateRefund(ctx context.Context, req RefundRequest) (ChannelRefund, error)
	// QueryRefund 查一笔退款现在的状态；渠道里没有这个退款单号时返回 State 为 ChannelRefundNotFound。
	QueryRefund(ctx context.Context, q RefundQuery) (ChannelRefund, error)
}

// RefundRequest 是发起退款的参数，金额只来自服务端。
type RefundRequest struct {
	// RefundNumber 是商户退款单号：退款 ID 的 Crockford Base32（与订单号同一种写法，26 位）。
	RefundNumber string
	OrderNumber  string
	ChannelApp   string
	ChannelTxnID string
	// AmountCents 是这次退多少；TotalCents 是订单实付（微信支付要求原订单金额）。
	AmountCents int64
	TotalCents  int64
	Currency    string
	// Reason 是退款原因，会出现在用户的退款消息里，不带内部细节。
	Reason string
}

// RefundQuery 指明渠道里的一笔退款。
type RefundQuery struct {
	RefundNumber string
	OrderNumber  string
	ChannelApp   string
}

// ChannelRefundState 是渠道里一笔退款的状态。
type ChannelRefundState string

const (
	// ChannelRefundNotFound 是渠道里没有这个退款单号（发起的请求没有到达渠道）。
	ChannelRefundNotFound ChannelRefundState = "not_found"
	// ChannelRefundProcessing 是渠道已受理、还没有结果。
	ChannelRefundProcessing ChannelRefundState = "processing"
	ChannelRefundSucceeded  ChannelRefundState = "succeeded"
	// ChannelRefundFailed 是渠道拒绝或关闭了这笔退款，钱没有退出去，用同一个单号重试也不会成功。
	ChannelRefundFailed ChannelRefundState = "failed"
	// ChannelRefundBlocked 是渠道暂时退不了（商户余额不足），这次申请没有被受理；补足后用同一个单号重试（渠道的建议）。
	ChannelRefundBlocked ChannelRefundState = "blocked"
	// ChannelRefundAbnormal 是退款异常（如微信支付退到已注销的银行卡），要在渠道的商户平台人工处理，处理后可能变为成功。
	ChannelRefundAbnormal ChannelRefundState = "abnormal"
)

// ChannelRefund 是渠道确认的一笔退款，由渠道适配层归一化。
type ChannelRefund struct {
	State ChannelRefundState
	// ChannelRefundID 是渠道的退款单号，受理后才有。
	ChannelRefundID string
	// AmountCents 是这笔退款的金额（不是订单累计退款），成功时与发起的金额核对。
	AmountCents int64
	// SucceededAt 是退款成功的时刻，只在成功时有值。
	SucceededAt *time.Time
	// Reason 是失败或异常的原因，给人看。
	Reason string
}

// RefundNumber 是退款 ID 对外的写法（发给渠道的商户退款单号）。
func RefundNumber(id string) string { return OrderNumber(id) }

// PaymentQuery 指明渠道里的一笔订单，事实都来自订单本身。
type PaymentQuery struct {
	OrderID     string
	OrderNumber string
	ChannelApp  string
	// Payer、Sandbox 是预下单时写进订单的付款人和环境（Invocation）。
	Payer   string
	Sandbox bool
}

// NotificationParser 是会主动通知我方的渠道。
type NotificationParser interface {
	Channel
	// ParseNotification 验签、解密并归一化一条通知；验签失败返回 ErrNotificationInvalid。通知里的商户号、应用与配置
	// 不一致也按验签失败处理。
	ParseNotification(ctx context.Context, n RawNotification) (*Notification, error)
	// Reply 是给渠道的应答。raw 是原始请求，n 是解析结果（解析失败时为 nil），ok 为 false 时渠道会重发：渠道按需用 raw
	// 回填（如加密应答要用请求里的 nonce），NotificationAnswered 的通知由渠道按 n.Answer 作答。
	Reply(raw RawNotification, n *Notification, ok bool) NotificationAck
}

// EndpointVerifier 是配置通知地址时要先校验地址的渠道（如微信消息推送的 GET 校验）。
type EndpointVerifier interface {
	NotificationParser
	// VerifyEndpoint 校验并应答；签名不对时返回 ErrNotificationInvalid。
	VerifyEndpoint(raw RawNotification) (NotificationAck, error)
}

// ChannelRefundReporter 是会通知在渠道里发起的退款（商户在渠道后台退款、用户向 Apple 申请退款）的渠道：通知里退款单号对不上
// 我方退款时，按渠道发起的退款记账并收回权益（Service.applyChannelRefund）。不实现的渠道，对不上的退款通知按找不到退款单处理。
type ChannelRefundReporter interface {
	NotificationParser
	ReportsChannelRefunds()
}

// RawNotification 是渠道发来的原始请求，验签要用未经解析的请求体。
type RawNotification struct {
	Header http.Header
	// Query 是 URL 的查询参数（如微信消息推送的签名参数）。
	Query url.Values
	Body  []byte
}

// NotificationKind 是一条通知怎么处理。
type NotificationKind string

const (
	// NotificationResult 是渠道告知的结果（支付、退款）：验签后写进收件箱，应答后异步处理。零值。
	NotificationResult NotificationKind = ""
	// NotificationSignal 是要当场处理、按处理结果应答的通知（如小程序虚拟支付的发货推送：应答成功即视为已发货）：不进收件箱，
	// 收到时对齐订单，只在订单发放了权益时应答成功。
	NotificationSignal NotificationKind = "signal"
	// NotificationAnswered 是渠道要我方作答的问询（如 iOS 退款问询），答复在 Answer 里，由 Reply 写回；不进收件箱。
	NotificationAnswered NotificationKind = "answered"
	// NotificationIgnored 是本渠道不处理的事件：应答成功，不入库。
	NotificationIgnored NotificationKind = "ignored"
)

// Notification 是归一化后的通知。只记录渠道现在说的状态，处理时与本地状态对齐，所以乱序和重复都不影响结果。
type Notification struct {
	Kind NotificationKind
	// Answer 是 NotificationAnswered 的答复内容，由渠道解释，不入库。
	Answer []byte `json:"-"`
	// NotificationID 是渠道给这条通知的唯一标识，(渠道, NotificationID) 去重。
	NotificationID string
	// OrderNumber 是我方的对外订单号（PaymentRequest.OrderNumber）。
	OrderNumber string
	// Payment 是支付成功的结果；通知的是其它状态时为 nil，处理时什么也不做。
	Payment *PaymentResult
	// RefundNumber 非空或 Refund 非空表示这是一条退款通知，此时 Payment 为 nil。RefundNumber 是我方的商户退款单号
	// （RefundRequest.RefundNumber），渠道发起的退款可能没有。Refund 是通知里（验过签的）退款状态；渠道的通知里没有完整的
	// 退款状态时为 nil，处理时向渠道查询。ChannelRefundReporter 渠道的退款通知必须带 Refund 和 Refund.ChannelRefundID。
	RefundNumber string
	Refund       *ChannelRefund
	// StoreEvent 是验签后的商店交易事件；普通支付通知为 nil。
	StoreEvent            *StoreEvent
	Type                  string
	TransactionID         string
	OriginalTransactionID string
}

// NotificationAck 是按渠道要求写回的 HTTP 应答。
type NotificationAck struct {
	Status      int
	ContentType string
	Body        []byte
}

// PaymentRequest 是预下单的参数，金额和币种只来自服务端。
type PaymentRequest struct {
	OrderID string
	// UserID 是下单用户：需要付款人身份的渠道（如微信 JSAPI 要 openid）据此查询或核对。
	UserID string
	// PayerCredential 是客户端随下单提交的一次性付款人凭据（如小程序 wx.login 的 code），渠道用它换出并核对付款人。
	PayerCredential string
	// OrderNumber 是对外订单号（Crockford Base32，26 位），作为渠道的商户订单号。
	OrderNumber string
	// ChannelApp 是订单上记的渠道应用（ResolveScene 给出的，或上架项的），重新预下单时与第一次相同。
	ChannelApp string
	Title      string
	// ExternalRef 是上架项的渠道商品标识（ProductRefs 渠道才有）。
	ExternalRef map[string]string
	// Quantity 是件数；ListAmountCents 是原价 × 件数，AmountCents 是实付（减去优惠后）。
	Quantity        int64
	ListAmountCents int64
	AmountCents     int64
	Currency        string
	ExpiresAt       time.Time
	Client          ClientContext
	// Scene 是 ResolveScene 解析出的支付场景（订单上存的那个）。
	Scene string
	// ClientIP 是用户终端的 IP，部分渠道（如微信 H5）要求上送。
	ClientIP string
}

// Channels 是全部已实现的渠道和其中已启用的那些：能力和启用分开，所有渠道都实现，配了凭证才启用。
type Channels struct {
	all     map[string]Channel
	order   []string
	enabled []string
}

// NewChannels 登记已实现的渠道；enabled 是配了凭证的渠道名，必须是 all 里的。
func NewChannels(all []Channel, enabled []string) Channels {
	c := Channels{all: map[string]Channel{}}
	for _, ch := range all {
		_, refunds := ch.(Refunder)
		if _, reports := ch.(ChannelRefundReporter); refunds && reports {
			// 两种退款的余额口径不同（我方发起时预留未完成的退款，渠道发起时只扣已成功的），同时声明会让我方退款成功时超出
			// 实付；接入这样的渠道时先统一口径再放开。
			panic("billing: channel " + ch.Name() + " cannot be both a Refunder and a ChannelRefundReporter")
		}
		c.all[ch.Name()] = ch
		c.order = append(c.order, ch.Name())
	}
	for _, name := range enabled {
		if _, ok := c.all[name]; !ok {
			panic("billing: enabled channel " + name + " is not implemented")
		}
		c.enabled = append(c.enabled, name)
	}
	return c
}

// get 返回已实现的渠道。
func (c Channels) get(name string) (Channel, bool) {
	ch, ok := c.all[name]
	return ch, ok
}

// ChannelOption 是后台配置上架项时一个渠道的能力：上架项的哪些字段怎么填由它决定，与 prepareListing 的校验同源。
type ChannelOption struct {
	Name    string
	Title   string
	Enabled bool
	// PriceSource 是这个渠道的上架项只能用的价格来源。
	PriceSource PriceSource
	// ProductKinds 是这个渠道能卖的商品类型，为空表示目前什么都不能卖。
	ProductKinds []ProductKind
	// Currencies 是我方定价时价格能用的币种；渠道定价时为空。
	Currencies []string
	// RequiresApp 表示上架项必须写渠道应用（如 Apple 的 bundle ID）。
	RequiresApp bool
	// RefKeys 是上架项必须写的渠道商品标识（external_ref 的 key），由 ProductRefs 声明；没声明的商店渠道是
	// StoreProductRefKey。
	RefKeys []RefKey
	// MerchantRefund 表示能在后台发起退款（Refunder）；不能时 RefundGuide 是给管理员的退款说明。
	MerchantRefund bool
	RefundGuide    string
}

// Options 按登记顺序返回全部已实现渠道的能力。
func (c Channels) Options() []ChannelOption {
	out := make([]ChannelOption, 0, len(c.order))
	for _, name := range c.order {
		ch := c.all[name]
		o := ChannelOption{Name: name, Title: ch.Title(), Enabled: slices.Contains(c.enabled, name)}
		o.RefKeys = refKeys(ch)
		_, o.MerchantRefund = ch.(Refunder)
		if g, ok := ch.(RefundGuide); ok && !o.MerchantRefund {
			o.RefundGuide = g.RefundGuide()
		}
		if _, ok := ch.(Store); ok {
			o.PriceSource, o.RequiresApp = PriceChannel, true
			o.ProductKinds = []ProductKind{ProductSubscription}
		} else {
			o.PriceSource = PriceMerchant
			for _, k := range []ProductKind{ProductSubscription, ProductNonRenewing, ProductConsumable, ProductNonConsumable} {
				if co, ok := checkoutFor(ch, k); ok {
					o.ProductKinds = append(o.ProductKinds, k)
					o.Currencies = co.Currencies()
				}
			}
		}
		out = append(out, o)
	}
	return out
}

// refKeys 是渠道的上架项必须写的渠道商品标识，后台表单（ChannelOption.RefKeys）和 prepareListing 的校验都用它。
func refKeys(ch Channel) []RefKey {
	if r, ok := ch.(ProductRefs); ok {
		return r.ProductRefKeys()
	}
	if _, ok := ch.(Store); ok {
		return []RefKey{{Key: StoreProductRefKey}}
	}
	return nil
}

func (c Channels) enabledChannel(name string) (Channel, bool) {
	if !slices.Contains(c.enabled, name) {
		return nil, false
	}
	return c.get(name)
}

// checkoutBlockedPlatforms 是不能用我方发起的支付（Checkout）卖数字商品的端：iOS App 内必须用 Apple 支付（App Store
// 规则），对所有我方发起支付的渠道都成立。iOS 上的浏览器是 web 端，不受影响。端由客户端自报，这一道防的是上架项配置
// 失误，主要靠上架项的可见范围挡住。
var checkoutBlockedPlatforms = []string{"ios"}

// checkoutFor 返回能卖这类商品的支付能力。我方发起支付的渠道卖一次性的商品；自动续费订阅要渠道托管订阅或商户托管扣款
// 的能力，随第一个这类渠道接入时加在这里，在那之前订阅商品不能上架。
func checkoutFor(ch Channel, kind ProductKind) (Checkout, bool) {
	if kind == ProductSubscription {
		return nil, false
	}
	c, ok := ch.(Checkout)
	return c, ok
}
