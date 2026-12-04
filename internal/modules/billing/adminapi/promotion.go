package adminapi

import (
	"net/http"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/httpserver"
)

func (h *Handler) ListBillingPromotions(c *echo.Context, params oapi.ListBillingPromotionsParams) error {
	p, err := httpserver.PageRequest(params.Page, params.Size)
	if err != nil {
		return err
	}
	f := domain.PromotionFilter{HasCode: params.HasCode, ProductID: value(params.ProductId)}
	for _, v := range value(params.Status) {
		f.Status = append(f.Status, domain.PromotionStatus(v))
	}
	r, err := h.service.ListPromotions(c.Request().Context(), f, p)
	if err != nil {
		return err
	}
	resp := oapi.BillingPromotionPage{Items: make([]oapi.BillingPromotion, 0, len(r.Items)), Total: r.Total, TotalCapped: r.TotalCapped}
	for _, v := range r.Items {
		resp.Items = append(resp.Items, toPromotion(v))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) CreateBillingPromotion(c *echo.Context) error {
	var req oapi.BillingPromotionCreateRequest
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	v := fromPromotionInput(req)
	if err := h.service.CreatePromotion(c.Request().Context(), v); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toPromotion(v))
}

func (h *Handler) GetBillingPromotion(c *echo.Context, id oapi.ID) error {
	v, err := h.service.GetPromotion(c.Request().Context(), id.String())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toPromotion(v))
}

func (h *Handler) UpdateBillingPromotion(c *echo.Context, id oapi.ID) error {
	var req oapi.BillingPromotionUpdateRequest
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	v := fromPromotionInput(oapi.BillingPromotionInput{
		Name: req.Name, Code: req.Code, ProductIds: req.ProductIds, Discount: req.Discount,
		Conditions: req.Conditions, TotalLimit: req.TotalLimit, OncePerUser: req.OncePerUser,
		StartsAt: req.StartsAt, EndsAt: req.EndsAt, Status: req.Status,
	})
	v.ID, v.Version = id.String(), req.Version
	if err := h.service.UpdatePromotion(c.Request().Context(), v); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toPromotion(v))
}
