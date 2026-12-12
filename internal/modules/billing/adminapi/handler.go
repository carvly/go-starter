// Package adminapi 是 billing 的后台 HTTP 适配器：Bind → Validate → 调 Service → 序列化。
package adminapi

import (
	"cmp"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/httpserver"
)

type Handler struct {
	service *domain.Service
}

func NewHandler(service *domain.Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) ListBillingProducts(c *echo.Context, params oapi.ListBillingProductsParams) error {
	p, err := httpserver.PageRequest(params.Page, params.Size)
	if err != nil {
		return err
	}
	sort := ""
	if params.Sort != nil {
		sort = string(*params.Sort)
	}
	s, err := page.ParseSort(sort, page.Sort{Field: "created_at", Desc: true}, domain.ProductSortFields...)
	if err != nil {
		return err
	}
	f := domain.ProductFilter{Keyword: value(params.Q)}
	for _, v := range value(params.Kind) {
		f.Kind = append(f.Kind, domain.ProductKind(v))
	}
	for _, v := range value(params.Status) {
		f.Status = append(f.Status, domain.ProductStatus(v))
	}
	r, err := h.service.ListProducts(c.Request().Context(), f, s, p)
	if err != nil {
		return err
	}
	ids := make([]string, len(r.Items))
	for i, v := range r.Items {
		ids[i] = v.ID
	}
	summaries, err := h.service.ListingSummaries(c.Request().Context(), ids)
	if err != nil {
		return err
	}
	resp := oapi.BillingProductPage{Items: make([]oapi.BillingProductSummary, 0, len(r.Items)), Total: r.Total, TotalCapped: r.TotalCapped}
	for _, v := range r.Items {
		resp.Items = append(resp.Items, toProductSummary(v, summaries[v.ID]))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) CreateBillingProduct(c *echo.Context) error {
	var req oapi.BillingProductInput
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	v := fromProductInput(req)
	if err := h.service.CreateProduct(c.Request().Context(), v); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toProduct(v))
}

func (h *Handler) GetBillingProduct(c *echo.Context, id oapi.ID) error {
	v, err := h.service.GetProduct(c.Request().Context(), id.String())
	if err != nil {
		return err
	}
	listings, err := h.service.ListingsByProduct(c.Request().Context(), id.String())
	if err != nil {
		return err
	}
	p := toProduct(v)
	resp := oapi.BillingProductDetail{
		Id: p.Id, Code: p.Code, Kind: p.Kind, Title: p.Title, Description: p.Description, Level: p.Level, Duration: p.Duration,
		Status: p.Status, Version: p.Version, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
		Listings: make([]oapi.BillingListing, 0, len(listings)),
	}
	for _, l := range listings {
		resp.Listings = append(resp.Listings, toListing(l))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) UpdateBillingProduct(c *echo.Context, id oapi.ID) error {
	var req oapi.BillingProductUpdateRequest
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	v := fromProductInput(oapi.BillingProductInput{
		Code: req.Code, Kind: req.Kind, Title: req.Title, Description: req.Description, Level: req.Level, Duration: req.Duration,
		Status: req.Status,
	})
	v.ID, v.Version = id.String(), req.Version
	if err := h.service.UpdateProduct(c.Request().Context(), v); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toProduct(v))
}

func (h *Handler) CreateBillingListing(c *echo.Context, id oapi.ID) error {
	var req oapi.BillingListingInput
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	v := fromListingInput(req)
	v.ProductID = id.String()
	if err := h.service.CreateListing(c.Request().Context(), v); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toListing(v))
}

func (h *Handler) UpdateBillingListing(c *echo.Context, id oapi.ID) error {
	var req oapi.BillingListingUpdateRequest
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	v := fromListingInput(oapi.BillingListingInput{
		Channel: req.Channel, ChannelApp: req.ChannelApp, ExternalRef: req.ExternalRef, PriceSource: req.PriceSource, AmountCents: req.AmountCents,
		Audience: req.Audience, StartsAt: req.StartsAt, EndsAt: req.EndsAt, Sort: req.Sort, Status: req.Status,
	})
	v.ID, v.Version = id.String(), req.Version
	if err := h.service.UpdateListing(c.Request().Context(), v); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toListing(v))
}

var _ oapi.ServerInterface = (*Handler)(nil)

func (h *Handler) ListBillingChannels(c *echo.Context) error {
	opts := h.service.ChannelOptions()
	resp := oapi.BillingChannelList{Items: make([]oapi.BillingChannel, 0, len(opts)), Currency: h.service.Currency()}
	for _, o := range opts {
		ch := oapi.BillingChannel{
			Name: o.Name, Title: o.Title, Enabled: o.Enabled, PriceSource: oapi.BillingPriceSource(o.PriceSource),
			ProductKinds: make([]oapi.BillingProductKind, 0, len(o.ProductKinds)),
			RequiresApp:  o.RequiresApp, RefKeys: make([]oapi.BillingChannelRefKey, 0, len(o.RefKeys)),
			MerchantRefund: o.MerchantRefund, RefundGuide: nonEmpty(o.RefundGuide),
		}
		for _, k := range o.RefKeys {
			ch.RefKeys = append(ch.RefKeys, oapi.BillingChannelRefKey{Key: k.Key, Title: cmp.Or(k.Title, k.Key), Hint: nonEmpty(k.Hint)})
		}
		for _, k := range o.ProductKinds {
			ch.ProductKinds = append(ch.ProductKinds, oapi.BillingProductKind(k))
		}
		resp.Items = append(resp.Items, ch)
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) GetBillingDefinitions(c *echo.Context) error {
	d := h.service.Definitions()
	resp := oapi.BillingDefinitions{
		Levels: make([]oapi.BillingLevelDefinition, 0, len(d.Levels)), EligibilityRules: toDefinitions(d.EligibilityRules),
		Platforms: toDefinitions(d.Platforms), Os: toDefinitions(d.OS),
	}
	for _, l := range d.Levels {
		resp.Levels = append(resp.Levels, oapi.BillingLevelDefinition{Level: l.Level, Title: l.Title})
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) GetBillingCapabilities(c *echo.Context) error {
	v, err := h.service.Capabilities(c.Request().Context())
	if err != nil {
		return err
	}
	levels := make(map[string][]domain.CapabilityRef, len(v.Levels))
	for level, refs := range v.Levels {
		levels[strconv.Itoa(level)] = refs
	}
	return c.JSON(http.StatusOK, oapi.BillingCapabilities{
		Levels: toCapabilityRefs(levels), EligibilityRules: toCapabilityRefs(v.EligibilityRules),
	})
}

func toCapabilityRefs(m map[string][]domain.CapabilityRef) oapi.BillingCapabilityRefs {
	out := make(oapi.BillingCapabilityRefs, len(m))
	for name, refs := range m {
		items := make([]oapi.BillingCapabilityRef, 0, len(refs))
		for _, r := range refs {
			items = append(items, oapi.BillingCapabilityRef{
				Kind: oapi.BillingCapabilityRefKind(r.Kind), Id: r.ID, Title: r.Title, Status: r.Status,
				Relation: oapi.BillingCapabilityRefRelation(r.Relation),
			})
		}
		out[name] = items
	}
	return out
}

func (h *Handler) ListBillingProductOptions(c *echo.Context, params oapi.ListBillingProductOptionsParams) error {
	var ids []string
	if v := strings.TrimSpace(value(params.Ids)); v != "" {
		ids = strings.Split(v, ",")
	}
	f := domain.ProductFilter{Keyword: strings.TrimSpace(value(params.Q))}
	for _, v := range value(params.Status) {
		f.Status = append(f.Status, domain.ProductStatus(v))
	}
	for _, v := range value(params.Kind) {
		f.Kind = append(f.Kind, domain.ProductKind(v))
	}
	items, err := h.service.ProductOptions(c.Request().Context(), f, ids)
	if err != nil {
		return err
	}
	resp := oapi.BillingProductOptionList{Items: make([]oapi.BillingProductOption, 0, len(items))}
	for _, p := range items {
		resp.Items = append(resp.Items, oapi.BillingProductOption{
			Id: p.ID, Code: p.Code, Title: p.Title, Kind: oapi.BillingProductKind(p.Kind), Level: p.Level, Status: oapi.BillingProductStatus(p.Status),
		})
	}
	return c.JSON(http.StatusOK, resp)
}

func toDefinitions(ds []domain.Definition) []oapi.BillingDefinition {
	out := make([]oapi.BillingDefinition, 0, len(ds))
	for _, d := range ds {
		out = append(out, oapi.BillingDefinition{Name: d.Name, Title: d.Title, Description: d.Description})
	}
	return out
}
