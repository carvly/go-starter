package domaintest

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"app.local/internal/modules/billing/domain"
)

// ConfirmingCheckout 是形如小程序虚拟支付的渠道替身：要求确认发货（DeliveryConfirmer）、会通知渠道里发起的退款
// （ChannelRefundReporter）、上架项要写道具 ID（ProductRefs）、ios 场景有最低单价（AmountFloor）、配置通知地址要先校验
// （EndpointVerifier）；不能关单、不能由商户退款。支付状态和通知编码借用 Inner。
type ConfirmingCheckout struct {
	Inner *Checkout
	// Sandbox 是预下单时给出的环境。
	Sandbox bool
	// MinIOSUnitCents 是 ios 场景的最低单价。
	MinIOSUnitCents int64
	// ConfirmErr 不为空时确认发货失败。
	ConfirmErr error
	// BeforeCreate 不为空时在预下单开始时调用（模拟预下单期间时间流逝）。
	BeforeCreate func()
	// QueryBlock 为 true 时查单一直等到 ctx 结束（模拟渠道没有应答）。
	QueryBlock bool

	mu sync.Mutex
	// Confirmed 是向渠道确认发货（调了"通知已发货"接口）的订单号。
	Confirmed []string
	// Queries 是收到的查单请求。
	Queries []domain.PaymentQuery
	// QueryDeadlines 是每次查单时 ctx 剩余的时限，没有时限时为 0。
	QueryDeadlines []time.Duration
	delivered      map[string]bool
}

func (c *ConfirmingCheckout) Name() string  { return c.Inner.Name() }
func (c *ConfirmingCheckout) Title() string { return c.Inner.Title() }

func (c *ConfirmingCheckout) ResolveScene(client domain.ClientContext, scene string) (string, string, error) {
	return c.Inner.ResolveScene(client, scene)
}

func (c *ConfirmingCheckout) Currencies() []string { return []string{"CNY"} }

// PayerOf 是替身换出的付款人标识：凭据 code-<用户> 换出 openid-<用户>。
func PayerOf(userID string) string { return "openid-" + userID }

// CreatePayment 要求付款人凭据：凭据必须是这个用户的（code-<用户>），否则返回 ErrPayerIdentityRequired。
func (c *ConfirmingCheckout) CreatePayment(ctx context.Context, req domain.PaymentRequest) (*domain.Invocation, error) {
	if c.BeforeCreate != nil {
		c.BeforeCreate()
	}
	if req.PayerCredential != "code-"+req.UserID {
		return nil, domain.ErrPayerIdentityRequired
	}
	inv, err := c.Inner.CreatePayment(ctx, req)
	if err != nil {
		return nil, err
	}
	inv.Payer, inv.Sandbox = PayerOf(req.UserID), c.Sandbox
	return inv, nil
}

func (c *ConfirmingCheckout) QueryPayment(ctx context.Context, q domain.PaymentQuery) (domain.PaymentStatus, error) {
	c.mu.Lock()
	c.Queries = append(c.Queries, q)
	var left time.Duration
	if d, ok := ctx.Deadline(); ok {
		left = time.Until(d)
	}
	c.QueryDeadlines = append(c.QueryDeadlines, left)
	block := c.QueryBlock
	c.mu.Unlock()
	if block {
		<-ctx.Done()
		return domain.PaymentStatus{}, ctx.Err()
	}
	return c.Inner.QueryPayment(ctx, q)
}

func (c *ConfirmingCheckout) ParseNotification(ctx context.Context, raw domain.RawNotification) (*domain.Notification, error) {
	return c.Inner.ParseNotification(ctx, raw)
}

// Reply 总是 HTTP 200：成功回 {"ErrCode":0}，失败回 {"ErrCode":1}，问询回 answered，不处理的事件回 success。
func (c *ConfirmingCheckout) Reply(_ domain.RawNotification, n *domain.Notification, ok bool) domain.NotificationAck {
	switch {
	case ok && n != nil && n.Kind == domain.NotificationIgnored:
		return domain.NotificationAck{Status: http.StatusOK, ContentType: "text/plain", Body: []byte("success")}
	case ok && n != nil && n.Kind == domain.NotificationAnswered:
		return domain.NotificationAck{Status: http.StatusOK, Body: []byte("answered")}
	case ok:
		return domain.NotificationAck{Status: http.StatusOK, ContentType: "application/json", Body: []byte(`{"ErrCode":0}`)}
	}
	return domain.NotificationAck{Status: http.StatusOK, ContentType: "application/json", Body: []byte(`{"ErrCode":1}`)}
}

// VerifyEndpoint 在 signature=valid 时原样回写 echostr。
func (c *ConfirmingCheckout) VerifyEndpoint(raw domain.RawNotification) (domain.NotificationAck, error) {
	if raw.Query.Get("signature") != "valid" {
		return domain.NotificationAck{}, domain.ErrNotificationInvalid
	}
	return domain.NotificationAck{Status: http.StatusOK, Body: []byte(raw.Query.Get("echostr"))}, nil
}

// MarkDelivered 模拟渠道把订单记为已发货（发货推送应答成功）。
func (c *ConfirmingCheckout) MarkDelivered(orderNumber string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.delivered == nil {
		c.delivered = map[string]bool{}
	}
	c.delivered[orderNumber] = true
}

// ConfirmDelivery 只对渠道里已支付、还没发货的订单调"通知已发货"，已发货的直接返回 nil。
func (c *ConfirmingCheckout) ConfirmDelivery(ctx context.Context, q domain.PaymentQuery) error {
	st, err := c.Inner.QueryPayment(ctx, q)
	if err != nil {
		return err
	}
	if st.State != domain.PaymentPaid {
		return errors.New("fake channel: order is not paid")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.delivered[q.OrderNumber] {
		return nil
	}
	if c.ConfirmErr != nil {
		return c.ConfirmErr
	}
	if c.delivered == nil {
		c.delivered = map[string]bool{}
	}
	c.delivered[q.OrderNumber] = true
	c.Confirmed = append(c.Confirmed, q.OrderNumber)
	return nil
}

func (c *ConfirmingCheckout) ProductRefKeys() []domain.RefKey {
	return []domain.RefKey{{Key: "productId", Title: "道具 ID"}}
}

func (c *ConfirmingCheckout) MinUnitAmountCents(scene, _ string) int64 {
	if scene == "ios" {
		return c.MinIOSUnitCents
	}
	return 0
}

func (c *ConfirmingCheckout) ReportsChannelRefunds() {}
