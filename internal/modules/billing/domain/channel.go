package domain

import (
	"context"
	"net/http"
	"slices"
	"time"
)

// Channel 是一个支付渠道。渠道按能力实现下面的接口（Checkout 等），流程按能力推导，不写 switch channel。
// 实现放在 billing 的渠道适配层，外部协议放在 internal/platform/payment/<渠道>。
type Channel interface {
	// Name 是渠道编码，如 wechatpay、alipay，写进上架项和订单。
	Name() string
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
	// 会用同样的订单再调一次，渠道要给出新的参数。请求本身不合适时返回 ErrPayerIdentityRequired（原样返回给客户端）；
	// 离订单过期太近、或渠道不再接受这个订单号时返回 ErrPaymentWindowClosed；其它错误按渠道暂时不可用处理。
	CreatePayment(ctx context.Context, req PaymentRequest) (*Invocation, error)
	// QueryPayment 查单，返回渠道里这笔订单现在的状态。
	QueryPayment(ctx context.Context, q PaymentQuery) (PaymentStatus, error)
}

// Invocation 是给客户端调起支付的参数。
type Invocation struct {
	Payload map[string]any
	// ExpiresAt 是渠道给出的参数本身的有效期（如微信 h5_url 5 分钟），已经扣掉余量；截到订单的有效期由 domain 负责，
	// 渠道不用管。
	ExpiresAt time.Time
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

// PaymentQuery 指明渠道里的一笔订单。
type PaymentQuery struct {
	OrderID     string
	OrderNumber string
	ChannelApp  string
}

// NotificationParser 是会主动通知我方的渠道。
type NotificationParser interface {
	Channel
	// ParseNotification 验签、解密并归一化一条通知；验签失败返回 ErrNotificationInvalid。通知里的商户号、应用与配置
	// 不一致也按验签失败处理。
	ParseNotification(ctx context.Context, n RawNotification) (*Notification, error)
	// Ack 是给渠道的应答：accepted 为 false 时渠道会重发。
	Ack(accepted bool) NotificationAck
}

// RawNotification 是渠道发来的原始请求，验签要用未经解析的请求体。
type RawNotification struct {
	Header http.Header
	Body   []byte
}

// Notification 是归一化后的通知。只记录渠道现在说的状态，处理时与本地状态对齐，所以乱序和重复都不影响结果。
type Notification struct {
	// NotificationID 是渠道给这条通知的唯一标识，(渠道, NotificationID) 去重。
	NotificationID string
	// OrderNumber 是我方的对外订单号（PaymentRequest.OrderNumber）。
	OrderNumber string
	// Payment 是支付成功的结果；通知的是其它状态时为 nil，处理时什么也不做。
	Payment *PaymentResult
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
	// UserID 是下单用户：需要付款人身份的支付方式（如微信 JSAPI 要 openid）据此查询。
	UserID string
	// OrderNumber 是对外订单号（Crockford Base32，26 位），作为渠道的商户订单号。
	OrderNumber string
	// ChannelApp 是订单上记的渠道应用（ResolveScene 给出的，或上架项的），重新预下单时与第一次相同。
	ChannelApp  string
	Title       string
	AmountCents int64
	Currency    string
	ExpiresAt   time.Time
	Client      ClientContext
	// Scene 是 ResolveScene 解析出的支付场景（订单上存的那个）。
	Scene string
	// ClientIP 是用户终端的 IP，部分支付方式（如微信 H5）要求上送。
	ClientIP string
}

// Channels 是全部已实现的渠道和其中已启用的那些：能力和启用分开，所有渠道都实现，配了凭证才启用。
type Channels struct {
	all     map[string]Channel
	enabled []string
}

// NewChannels 登记已实现的渠道；enabled 是配了凭证的渠道名，必须是 all 里的。
func NewChannels(all []Channel, enabled []string) Channels {
	c := Channels{all: map[string]Channel{}}
	for _, ch := range all {
		c.all[ch.Name()] = ch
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
