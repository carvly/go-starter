// Package adminapi 是 billing 的后台 HTTP 适配器：Bind → Validate → 调 Service → 序列化。
package adminapi

import (
	"net/http"
	"slices"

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
	var req oapi.BillingProductCreateRequest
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
	resp := oapi.BillingProductDetail{
		Id: v.ID, Code: v.Code, Kind: oapi.BillingProductKind(v.Kind), Title: v.Title, Description: nonEmpty(v.Description),
		Period: nonEmpty(v.Period), Status: oapi.BillingProductStatus(v.Status), Version: v.Version,
		CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt, Grants: make([]oapi.BillingGrant, 0, len(v.Grants)),
		Listings: make([]oapi.BillingListing, 0, len(listings)),
	}
	for _, g := range v.Grants {
		resp.Grants = append(resp.Grants, toGrant(g))
	}
	if v.PurchaseRequires != nil {
		resp.PurchaseRequires = &oapi.BillingRequirement{Group: v.PurchaseRequires.Group, MinTierLevel: v.PurchaseRequires.MinTierLevel}
	}
	if v.Trial != nil {
		rules := slices.Clone(v.Trial.Rules)
		resp.Trial = &oapi.BillingTrial{Duration: v.Trial.Duration, Rules: &rules}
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
		Code: req.Code, Kind: req.Kind, Title: req.Title, Description: req.Description, Period: req.Period,
		Grants: req.Grants, PurchaseRequires: req.PurchaseRequires, Trial: req.Trial, Status: req.Status,
	})
	v.ID, v.Version = id.String(), req.Version
	if err := h.service.UpdateProduct(c.Request().Context(), v); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toProduct(v))
}

func (h *Handler) CreateBillingListing(c *echo.Context, id oapi.ID) error {
	var req oapi.BillingListingCreateRequest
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
		Channel: req.Channel, ChannelApp: req.ChannelApp, ExternalRef: req.ExternalRef, PriceSource: req.PriceSource,
		Audience: req.Audience, StartsAt: req.StartsAt, EndsAt: req.EndsAt, Sort: req.Sort, Status: req.Status, Prices: req.Prices,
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
	resp := oapi.BillingChannelList{Items: make([]oapi.BillingChannel, 0, len(opts))}
	for _, o := range opts {
		ch := oapi.BillingChannel{
			Name: o.Name, Title: o.Title, Enabled: o.Enabled, PriceSource: oapi.BillingPriceSource(o.PriceSource),
			ProductKinds: make([]oapi.BillingProductKind, 0, len(o.ProductKinds)), Currencies: nonNil(o.Currencies),
			RequiresApp: o.RequiresApp, RefKeys: nonNil(o.RefKeys),
		}
		for _, k := range o.ProductKinds {
			ch.ProductKinds = append(ch.ProductKinds, oapi.BillingProductKind(k))
		}
		resp.Items = append(resp.Items, ch)
	}
	return c.JSON(http.StatusOK, resp)
}
