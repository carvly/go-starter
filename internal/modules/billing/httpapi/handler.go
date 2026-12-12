// Package httpapi 是 billing 的前台接入层：Bind → Validate → 调 Service → 序列化，不含业务规则。
package httpapi

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	"app.local/internal/kit/errs"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/httpapi/oapi"
	"app.local/internal/platform/httpserver"
)

// errIdempotencyKeyInvalid 检查的是请求头本身，所以定义在接入层。
var errIdempotencyKeyInvalid = errs.New(errs.KindInvalid, "idempotency_key_invalid",
	"请求头 Idempotency-Key 必须是 1–64 个可见 ASCII 字符")

type Handler struct {
	service *domain.Service
}

var _ oapi.ServerInterface = (*Handler)(nil)

func NewHandler(s *domain.Service) *Handler { return &Handler{service: s} }

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func clientContext(platform, os, version *string, channels []string) domain.ClientContext {
	info := httpserver.ClientInfo{Platform: deref(platform), OS: deref(os), Version: deref(version)}.Sanitized()
	var chs []string
	for _, c := range channels {
		if c = strings.TrimSpace(c); c != "" {
			chs = append(chs, c)
		}
	}
	return domain.ClientContext{
		Platform: info.Platform, OS: info.OS, Version: info.Version, Channels: chs,
	}
}

func (h *Handler) GetBillingCatalog(c *echo.Context, params oapi.GetBillingCatalogParams) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	client := clientContext(params.XClientPlatform, params.XClientOS, params.XClientVersion, channelNames(deref(params.Channels)))
	items, err := h.service.Catalog(c.Request().Context(), s.UserID, client)
	if err != nil {
		return err
	}
	out := oapi.BillingCatalog{Currency: h.service.Currency(), Items: make([]oapi.BillingCatalogItem, 0, len(items))}
	for _, it := range items {
		out.Items = append(out.Items, h.catalogItem(it))
	}
	return c.JSON(http.StatusOK, out)
}

func (h *Handler) catalogItem(it domain.CatalogItem) oapi.BillingCatalogItem {
	p := it.Product
	out := oapi.BillingCatalogItem{
		ProductCode: p.Code, Kind: oapi.BillingCatalogItemKind(p.Kind), Title: p.Title, Description: p.Description,
		Level: p.Level, LevelTitle: h.service.LevelTitle(p.Level), Duration: optional(p.Duration),
		Purchasable: it.Ineligible == nil, Options: []oapi.BillingCatalogOption{},
	}
	if code, message, ok := reason(it.Ineligible); ok {
		out.UnavailableReason = new(oapi.BillingCatalogItemUnavailableReason(code))
		out.UnavailableMessage = &message
	}
	for _, l := range it.Listings {
		o := oapi.BillingCatalogOption{
			ListingId: l.ID, Channel: oapi.BillingChannel(l.Channel), PriceSource: oapi.BillingCatalogOptionPriceSource(l.PriceSource),
			AmountCents: optional(l.AmountCents),
		}
		// 渠道标识只有渠道定价时客户端才用（向商店 SDK 查价格、发起购买）；我方定价时只给服务端签名用。
		if l.PriceSource == domain.PriceChannel && len(l.ExternalRef) > 0 {
			o.ExternalRef = &l.ExternalRef
		}
		if promo, ok := it.Promotions[l.ID]; ok {
			o.PromotionPrice = &oapi.BillingPromotionPrice{AmountCents: promo.AmountCents, PromotionName: promo.Name}
		}
		out.Options = append(out.Options, o)
	}
	if it.Subscription != nil {
		subscription := h.subscriptionForAPI(it.Subscription)
		out.Subscription = &subscription
	}
	return out
}

// reason 是判断函数给出的不能买、不能领的原因：错误码和给用户看的文案。不是业务错误时 ok 为 false。
func reason(err error) (code, message string, ok bool) {
	e, ok := errs.As(err)
	if !ok {
		return "", "", false
	}
	return e.Code, e.Message, true
}

func optional[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}

// validIdempotencyKey 执行 spec 里 IdempotencyKey 参数的 minLength、maxLength、pattern：生成的绑定代码只检查参数的
// type 和 format，其它约束要在 handler 里执行（见 docs/agents/http.md 的"spec-first 流程"）。
func validIdempotencyKey(k string) bool {
	if k == "" || len(k) > 64 {
		return false
	}
	for i := range len(k) {
		if k[i] < 0x21 || k[i] > 0x7e {
			return false
		}
	}
	return true
}

func (h *Handler) CreateBillingOrder(c *echo.Context, params oapi.CreateBillingOrderParams) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	if !validIdempotencyKey(params.IdempotencyKey) {
		return errIdempotencyKeyInvalid
	}
	var body oapi.CreateBillingOrderRequest
	if err := c.Bind(&body); err != nil {
		return err
	}
	if err := c.Validate(&body); err != nil {
		return err
	}
	o, err := h.service.CreateOrder(c.Request().Context(), s.UserID, domain.CreateOrderInput{
		ListingID:      strings.ToLower(body.ListingId),
		Quantity:       deref(body.Quantity),
		IdempotencyKey: params.IdempotencyKey,
		Client:         clientContext(params.XClientPlatform, params.XClientOS, params.XClientVersion, channelNames(deref(body.Channels))),
		PaymentScene:   strings.TrimSpace(string(deref(body.PaymentScene))),
		ClientIP:       c.RealIP(),
		PromotionCode:  deref(body.PromotionCode),
		// 每个渠道的付款人凭据各用一个字段名（与客户端的 SDK 对应），domain 只认通用的 PayerCredential。
		PayerCredential: strings.TrimSpace(deref(body.WechatLoginCode)),
	})
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, order(o))
}

// channelNames 是客户端声明的渠道编码；不认识的编码原样交给 domain，由它按已启用的渠道过滤。
func channelNames(chs []oapi.BillingChannel) []string {
	out := make([]string, len(chs))
	for i, ch := range chs {
		out[i] = string(ch)
	}
	return out
}

func order(o *domain.Order) oapi.BillingOrder {
	out := oapi.BillingOrder{
		Id: o.ID, Number: o.Number(), ProductCode: o.ProductCode, Kind: oapi.BillingOrderKind(o.Kind), Channel: oapi.BillingChannel(o.Channel), Quantity: o.Quantity,
		ListAmountCents: o.ListAmountCents, AmountCents: o.AmountCents, DiscountCents: optional(o.DiscountCents),
		PromotionCode: optional(o.PromotionCode), RefundedCents: o.RefundedCents, Currency: o.Currency, Status: oapi.BillingOrderStatus(o.Status),
		ExpiresAt: o.ExpiresAt, PaidAt: o.PaidAt, CreatedAt: o.CreatedAt, PaymentScene: optional(oapi.BillingPaymentScene(o.PaymentScene)),
		Origin: oapi.BillingOrderOrigin(o.Origin), SubscriptionId: optional(o.SubscriptionID),
		Ownership: oapi.BillingOrderOwnership(o.Ownership), Sandbox: o.Sandbox, AmountKnown: o.AmountKnown,
	}
	if o.Status == domain.OrderPending && o.ClientPayload != nil {
		out.ClientPayload = &o.ClientPayload
	}
	return out
}

func (h *Handler) GetBillingTrial(c *echo.Context, params oapi.GetBillingTrialParams) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	client := clientContext(params.XClientPlatform, params.XClientOS, params.XClientVersion, nil)
	offer, err := h.service.AvailableTrial(c.Request().Context(), s.UserID, client)
	if err != nil {
		return err
	}
	t := offer.Trial
	out := oapi.BillingTrial{Enabled: t.Enabled, Available: offer.Unavailable == nil}
	if t.Enabled {
		out.Level, out.Duration = &t.Level, &t.Duration
		out.LevelTitle = new(h.service.LevelTitle(t.Level))
	}
	if code, message, ok := reason(offer.Unavailable); ok {
		out.UnavailableReason = new(oapi.BillingTrialUnavailableReason(code))
		out.UnavailableMessage = &message
	}
	return c.JSON(http.StatusOK, out)
}

func (h *Handler) StartBillingTrial(c *echo.Context, params oapi.StartBillingTrialParams) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	client := clientContext(params.XClientPlatform, params.XClientOS, params.XClientVersion, nil)
	a, err := h.service.StartTrial(c.Request().Context(), s.UserID, client)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, h.award(a))
}

func (h *Handler) RedeemBillingCode(c *echo.Context, params oapi.RedeemBillingCodeParams) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	var body oapi.RedeemBillingCodeRequest
	if err := c.Bind(&body); err != nil {
		return err
	}
	if err := c.Validate(&body); err != nil {
		return err
	}
	client := clientContext(params.XClientPlatform, params.XClientOS, params.XClientVersion, nil)
	a, err := h.service.Redeem(c.Request().Context(), s.UserID, body.Code, client)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, h.award(a))
}

func (h *Handler) award(a *domain.Award) oapi.BillingAward {
	return oapi.BillingAward{
		Id: a.ID, Source: oapi.BillingAwardSource(a.Source), Level: a.Level, LevelTitle: h.service.LevelTitle(a.Level),
		Duration: a.Duration, CreatedAt: a.CreatedAt,
	}
}

func (h *Handler) GetBillingOrder(c *echo.Context, id oapi.ID) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	o, err := h.service.Order(c.Request().Context(), s.UserID, id.String())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, order(o))
}

func (h *Handler) CancelBillingOrder(c *echo.Context, id oapi.ID) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	o, err := h.service.CancelOrder(c.Request().Context(), s.UserID, id.String())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, order(o))
}

func (h *Handler) ListBillingOrders(c *echo.Context, params oapi.ListBillingOrdersParams) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	items, next, err := h.service.Orders(c.Request().Context(), s.UserID, deref(params.Cursor), deref(params.Limit))
	if err != nil {
		return err
	}
	out := oapi.BillingOrderList{Items: []oapi.BillingOrder{}, NextCursor: optional(next)}
	for _, o := range items {
		out.Items = append(out.Items, order(o))
	}
	return c.JSON(http.StatusOK, out)
}

func (h *Handler) GetBillingMembership(c *echo.Context) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	m, err := h.service.Membership(c.Request().Context(), s.UserID)
	if err != nil {
		return err
	}
	out := oapi.BillingMembership{
		Level: m.Level, LevelTitle: optional(h.service.LevelTitle(m.Level)), ValidUntil: m.ValidUntil,
		Current: make([]oapi.BillingMembershipSegment, 0, len(m.Current)), Queued: make([]oapi.BillingQueuedTerm, 0, len(m.Queued)),
		Subscriptions: make([]oapi.BillingSubscription, 0, len(m.Subscriptions)),
	}
	for _, seg := range m.Current {
		out.Current = append(out.Current, oapi.BillingMembershipSegment{
			Source: oapi.BillingMembershipSegmentSource(seg.SourceType), Level: seg.Level, LevelTitle: h.service.LevelTitle(seg.Level),
			StartsAt: seg.StartsAt, EndsAt: seg.EndsAt,
		})
	}
	for _, q := range m.Queued {
		out.Queued = append(out.Queued, oapi.BillingQueuedTerm{
			Source: oapi.BillingQueuedTermSource(q.Term.SourceType), Level: q.Term.Level, LevelTitle: h.service.LevelTitle(q.Term.Level),
			StartsAt: q.StartsAt, EndsAt: q.EndsAt, WaitingFor: oapi.BillingQueuedTermWaitingFor(q.WaitingFor),
		})
	}
	for _, sub := range m.Subscriptions {
		out.Subscriptions = append(out.Subscriptions, h.subscriptionForAPI(sub))
	}
	return c.JSON(http.StatusOK, out)
}

// ReceiveBillingNotification 把原始请求交给渠道验签，应答原样写回：状态码和内容由渠道决定，不走统一的错误格式。查询参数
// 按原始值交给渠道验签，不用生成的 params。
func (h *Handler) ReceiveBillingNotification(c *echo.Context, channel oapi.NotifyChannel, _ oapi.ReceiveBillingNotificationParams) error {
	body, err := io.ReadAll(c.Request().Body)
	if err != nil {
		return fmt.Errorf("billing: read notification body: %w", err)
	}
	ack, err := h.service.ReceiveNotification(c.Request().Context(), string(channel), domain.RawNotification{
		Header: c.Request().Header, Query: c.Request().URL.Query(), Body: body,
	})
	if err != nil {
		return err
	}
	return writeAck(c, ack)
}

// VerifyBillingNotificationEndpoint 处理渠道配置通知地址时的 GET 校验，应答原样写回。
func (h *Handler) VerifyBillingNotificationEndpoint(c *echo.Context, channel oapi.NotifyChannel, _ oapi.VerifyBillingNotificationEndpointParams) error {
	ack, err := h.service.VerifyNotificationEndpoint(c.Request().Context(), string(channel), domain.RawNotification{
		Header: c.Request().Header, Query: c.Request().URL.Query(),
	})
	if err != nil {
		return err
	}
	return writeAck(c, ack)
}

func writeAck(c *echo.Context, ack domain.NotificationAck) error {
	if len(ack.Body) == 0 {
		return c.NoContent(ack.Status)
	}
	return c.Blob(ack.Status, ack.ContentType, ack.Body)
}
