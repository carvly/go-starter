package domain

import (
	"strings"
	"time"
	"uuid"
)

// OrderStatus 是订单状态：pending → paid / closed；关单后收到支付成功照常入账（已收到的钱一定履约）。
type OrderStatus string

const (
	OrderPending OrderStatus = "pending"
	OrderPaid    OrderStatus = "paid"
	OrderClosed  OrderStatus = "closed"
)

// Fulfillment 是订单入账时的发放结果。
type Fulfillment string

const (
	// FulfillmentNone 是还没入账，或是不经入账发放的商店订阅订单。
	FulfillmentNone Fulfillment = ""
	// FulfillmentDelivered 是入账时发放了权益。
	FulfillmentDelivered Fulfillment = "delivered"
	// FulfillmentUndeliverable 是入账时已不满足购买资格、没有发放，已发起全额退款（渠道不能退款时记了待处理）。
	FulfillmentUndeliverable Fulfillment = "undeliverable"
)

// OrderKind 是订单的类型。
type OrderKind string

const (
	OrderKindPurchase OrderKind = "purchase"
	// OrderKindRenewal 是同商品的商店订阅续费；首购和级别变化仍是 purchase。
	OrderKindRenewal OrderKind = "renewal"
)

// Order 是一笔订单：一单一渠道，一单一个商品。会员卡的时长在订单变为 paid 的同一事务里放进时间线，不另设发放状态。
type Order struct {
	ID          string
	UserID      string
	ProductID   string
	ProductCode string
	ListingID   string
	// Kind 是购买或订阅续费。
	Kind       OrderKind
	Channel    string
	ChannelApp string
	Origin     OrderOrigin
	// SubscriptionID、PeriodStart、PeriodEnd 只对商店订阅交易有值。
	SubscriptionID string
	PeriodStart    *time.Time
	PeriodEnd      *time.Time
	Ownership      Ownership
	// Sandbox 是这笔订单走的是不是渠道的测试环境：商店交易按交易本身写，我方发起的支付按渠道预下单时给出的写（Invocation）；
	// 查单、确认发货都用它，不按当前配置猜。
	Sandbox     bool
	AmountKnown bool
	// Payer 是渠道预下单时核对过的付款人标识（如小程序的 openid），渠道查单、确认发货用它，不再向用户模块查询；不需要付款人的
	// 渠道为空。
	Payer string
	// Quantity 是件数：会员卡可以一次买多件（时长 × 件数），订阅是 1。
	Quantity int64
	// ListAmountCents 是原价 × 件数；AmountCents 是下单金额（我方定价时由服务端算出）= 原价 × 件数 − DiscountCents。
	ListAmountCents int64
	AmountCents     int64
	// PromotionID、DiscountCents 是这单用的优惠和减了多少，没有优惠时为空和 0；PromotionCode 是下单时输入的优惠码
	// （规范化后），参与幂等比较，自动适用的优惠为空。
	PromotionID   string
	PromotionCode string
	DiscountCents int64
	// RefundedCents 是已成功退款的累计金额。
	RefundedCents int64
	Currency      string
	Status        OrderStatus
	// Fulfillment 是入账时是否发放了权益，与 paid 同一次写入。
	Fulfillment Fulfillment
	// DeliveryConfirmedAt 是核实渠道不再等待发货的时刻（已发货，或已转入退款），只对要求确认发货的渠道
	// （DeliveryConfirmer）有值。
	DeliveryConfirmedAt *time.Time
	// CheckAttempts、NextCheckAt 是定时任务取出这笔订单向渠道核对（过期关单、确认发货）的次数和下次可再取的时刻：
	// 对不齐的订单退避，不挡住后面的订单。入账时清零。
	CheckAttempts int
	NextCheckAt   *time.Time
	// ChannelTxnID 是渠道交易号，(Channel, ChannelTxnID) 唯一，支付成功时写入。
	ChannelTxnID string
	// PaymentScene 是下单时解析出的支付场景（Checkout.ResolveScene），参与幂等比较；没有场景之分的渠道为空。
	PaymentScene string
	// ClientPayload 是给客户端调起支付的参数，预下单成功后写入；ClientPayloadExpiresAt 是它的有效期，过期后对客户端
	// 不再返回，同一个 Idempotency-Key 重试时重新预下单。
	ClientPayload          map[string]any
	ClientPayloadExpiresAt *time.Time
	IdempotencyKey         string
	// ClientPlatform、ClientVersion 只用于统计。
	ClientPlatform string
	ClientVersion  string
	ExpiresAt      time.Time
	PaidAt         *time.Time
	ClosedAt       *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Number 是对外的订单号：订单 ID 的 Crockford Base32 写法，26 位，满足各渠道商户订单号的字符和长度要求。
func (o *Order) Number() string { return OrderNumber(o.ID) }

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// OrderNumber 把 UUID 的 128 位写成 26 位 Crockford Base32（首位只有 3 位有效）。id 不是合法 UUID 时返回空串。
func OrderNumber(id string) string {
	u, err := uuid.Parse(id)
	if err != nil {
		return ""
	}
	var out [26]byte
	// 128 位按 5 位一组从低位取，最高的一组只有 3 位。
	var hi, lo uint64
	for i := range 8 {
		hi = hi<<8 | uint64(u[i])
		lo = lo<<8 | uint64(u[i+8])
	}
	for i := 25; i >= 0; i-- {
		out[i] = crockford[lo&31]
		lo = lo>>5 | hi<<59
		hi >>= 5
	}
	return string(out[:])
}

// ParseOrderNumber 是 OrderNumber 的逆运算，不区分大小写，按 Crockford 的规则把 O 当 0、I/L 当 1。
func ParseOrderNumber(s string) (string, bool) {
	if len(s) != 26 {
		return "", false
	}
	var hi, lo uint64
	for i := range 26 {
		c := strings.ToUpper(s[i : i+1])
		switch c {
		case "O":
			c = "0"
		case "I", "L":
			c = "1"
		}
		v := strings.Index(crockford, c)
		if v < 0 || (i == 0 && v > 7) {
			return "", false
		}
		hi = hi<<5 | lo>>59
		lo = lo<<5 | uint64(v)
	}
	var u uuid.UUID
	for i := range 8 {
		u[7-i] = byte(hi >> (8 * i))
		u[15-i] = byte(lo >> (8 * i))
	}
	return u.String(), true
}

// PaymentResult 是渠道确认的一笔支付（通知或查单的结果），由渠道适配层归一化。
type PaymentResult struct {
	// ChannelApp 是渠道确认的应用（如微信 appid），入账时与订单上记的核对；渠道不区分应用时为空。
	ChannelApp   string
	ChannelTxnID string
	AmountCents  int64
	Currency     string
	PaidAt       time.Time
}

// Payable 报告订单在 now 还能不能支付：pending 且没过期。
func (o *Order) Payable(now time.Time) bool {
	return o.Status == OrderPending && now.Before(o.ExpiresAt)
}

// invocationValid 报告存下的调起参数在 now 还能不能用。
func (o *Order) invocationValid(now time.Time) bool {
	return o.ClientPayload != nil && o.ClientPayloadExpiresAt != nil && now.Before(*o.ClientPayloadExpiresAt)
}
