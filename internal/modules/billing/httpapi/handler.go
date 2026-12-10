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
	cat, err := h.service.Catalog(c.Request().Context(), s.UserID, client)
	if err != nil {
		return err
	}
	out := oapi.BillingCatalog{Groups: []oapi.BillingCatalogGroup{}, Addons: []oapi.BillingCatalogItem{}, Quota: balances(cat.Quota)}
	for _, g := range cat.Groups {
		og := oapi.BillingCatalogGroup{Group: g.Group, CurrentLevel: g.CurrentLevel, CurrentValidUntil: g.CurrentValidUntil, Tiers: []oapi.BillingCatalogItem{}}
		for _, it := range g.Tiers {
			og.Tiers = append(og.Tiers, h.catalogItem(it))
		}
		out.Groups = append(out.Groups, og)
	}
	for _, it := range cat.Addons {
		out.Addons = append(out.Addons, h.catalogItem(it))
	}
	return c.JSON(http.StatusOK, out)
}

func (h *Handler) catalogItem(it domain.CatalogItem) oapi.BillingCatalogItem {
	p := it.Product
	out := oapi.BillingCatalogItem{
		ProductCode: p.Code, Kind: oapi.BillingCatalogItemKind(p.Kind), Title: p.Title, Description: p.Description,
		Eligible: it.Eligible, Grants: []oapi.BillingGrant{}, Options: []oapi.BillingCatalogOption{},
	}
	if p.Period != "" {
		out.Period = &p.Period
	}
	if it.Relation != "" {
		out.Level = &it.Level
		out.Relation = new(oapi.BillingCatalogItemRelation(it.Relation))
	}
	for _, g := range p.Grants {
		out.Grants = append(out.Grants, grant(g))
	}
	for _, l := range it.Listings {
		o := oapi.BillingCatalogOption{
			ListingId: l.ID, Channel: oapi.BillingChannel(l.Channel), PriceSource: oapi.BillingCatalogOptionPriceSource(l.PriceSource), Prices: []oapi.BillingPrice{},
		}
		// 渠道标识只有渠道定价时客户端才用（向商店 SDK 查价格、发起购买）；我方定价时只给服务端签名用。
		if l.PriceSource == domain.PriceChannel && len(l.ExternalRef) > 0 {
			o.ExternalRef = &l.ExternalRef
		}
		for _, pr := range l.Prices {
			o.Prices = append(o.Prices, oapi.BillingPrice{Currency: pr.Currency, AmountCents: pr.AmountCents})
			if promo, ok := it.Promotions[l.ID][pr.Currency]; ok {
				if o.PromotionPrices == nil {
					o.PromotionPrices = &[]oapi.BillingPromotionPrice{}
				}
				*o.PromotionPrices = append(*o.PromotionPrices, oapi.BillingPromotionPrice{
					Currency: pr.Currency, AmountCents: promo.AmountCents, PromotionName: promo.Name,
				})
			}
		}
		out.Options = append(out.Options, o)
	}
	if it.Subscription != nil {
		subscription := h.subscriptionForAPI(it.Subscription)
		out.Subscription = &subscription
	}
	return out
}

func optional[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}

func grant(g domain.Grant) oapi.BillingGrant {
	out := oapi.BillingGrant{
		Type: oapi.BillingGrantType(g.Type), Group: optional(g.Group), Level: optional(g.Level), Key: optional(g.Key),
		Duration: optional(g.Duration), Amount: optional(g.Amount), Per: optional(g.Per), ValidFor: optional(g.ValidFor),
	}
	if g.Kind != "" {
		out.Kind = new(oapi.BillingGrantKind(g.Kind))
	}
	return out
}

func balances(bs []domain.QuotaBalance) []oapi.BillingQuotaBalance {
	out := []oapi.BillingQuotaBalance{}
	for _, b := range bs {
		byKind := map[string]int64{}
		for kind, n := range b.ByKind {
			if n > 0 {
				byKind[string(kind)] = n
			}
		}
		ob := oapi.BillingQuotaBalance{Key: b.Key, Total: b.Total, Debt: b.Debt, ByKind: byKind}
		if b.NextExpiry != nil {
			ob.NextExpiry = &oapi.BillingQuotaExpiry{At: b.NextExpiry.At, Amount: b.NextExpiry.Amount}
		}
		out = append(out, ob)
	}
	return out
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
		Currency:       deref(body.Currency),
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

func (h *Handler) ListBillingTrials(c *echo.Context, params oapi.ListBillingTrialsParams) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	client := clientContext(params.XClientPlatform, params.XClientOS, params.XClientVersion, nil)
	offers, err := h.service.AvailableTrials(c.Request().Context(), s.UserID, client)
	if err != nil {
		return err
	}
	out := oapi.BillingTrialList{Items: make([]oapi.BillingTrial, 0, len(offers))}
	for _, o := range offers {
		p := o.Product
		item := oapi.BillingTrial{
			TierGroup: o.Trial.TierGroup, Level: o.Level, Duration: o.Trial.Duration, ProductCode: p.Code, Title: p.Title,
			Description: p.Description, Grants: make([]oapi.BillingGrant, 0, len(p.Grants)),
		}
		for _, g := range p.Grants {
			item.Grants = append(item.Grants, grant(g))
		}
		out.Items = append(out.Items, item)
	}
	return c.JSON(http.StatusOK, out)
}

func (h *Handler) StartBillingTrial(c *echo.Context, params oapi.StartBillingTrialParams) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	var body oapi.StartBillingTrialRequest
	if err := c.Bind(&body); err != nil {
		return err
	}
	if err := c.Validate(&body); err != nil {
		return err
	}
	ctx := c.Request().Context()
	client := clientContext(params.XClientPlatform, params.XClientOS, params.XClientVersion, nil)
	a, err := h.service.StartTrial(ctx, s.UserID, strings.TrimSpace(body.TierGroup), client)
	if err != nil {
		return err
	}
	p, err := h.service.GetProduct(ctx, a.ProductID)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, award(a, p.Code))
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
	ctx := c.Request().Context()
	client := clientContext(params.XClientPlatform, params.XClientOS, params.XClientVersion, nil)
	a, err := h.service.Redeem(ctx, s.UserID, body.Code, client)
	if err != nil {
		return err
	}
	p, err := h.service.GetProduct(ctx, a.ProductID)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, award(a, p.Code))
}

func award(a *domain.Award, productCode string) oapi.BillingAward {
	return oapi.BillingAward{
		Id: a.ID, Source: oapi.BillingAwardSource(a.Source), ProductCode: productCode, Quantity: a.Quantity, CreatedAt: a.CreatedAt,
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

func (h *Handler) ListBillingEntitlements(c *echo.Context) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	es, err := h.service.Entitlements(c.Request().Context(), s.UserID)
	if err != nil {
		return err
	}
	out := oapi.BillingEntitlementList{Items: []oapi.BillingEntitlement{}}
	for _, e := range es {
		out.Items = append(out.Items, oapi.BillingEntitlement{Type: oapi.BillingEntitlementType(e.Type), Name: e.Name, Level: e.Level, ValidUntil: e.ValidUntil})
	}
	return c.JSON(http.StatusOK, out)
}

func (h *Handler) GetBillingQuota(c *echo.Context) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	bs, err := h.service.Balances(c.Request().Context(), s.UserID)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, oapi.BillingQuota{Items: balances(bs)})
}

func (h *Handler) ListBillingUsages(c *echo.Context, params oapi.ListBillingUsagesParams) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	items, next, err := h.service.Usages(c.Request().Context(), s.UserID, deref(params.Cursor), deref(params.Limit))
	if err != nil {
		return err
	}
	out := oapi.BillingUsageList{Items: []oapi.BillingUsage{}, NextCursor: optional(next)}
	for _, u := range items {
		out.Items = append(out.Items, oapi.BillingUsage{
			UsageId: u.UsageID, Key: u.Key, Meter: u.Meter, Quantity: u.Quantity, Amount: u.Amount, Overdraft: u.Overdraft,
			OccurredAt: u.OccurredAt, CreatedAt: u.CreatedAt,
		})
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
