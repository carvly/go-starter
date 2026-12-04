package adminapi

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/httpserver"
)

func (h *Handler) ListBillingRedeemBatches(c *echo.Context, params oapi.ListBillingRedeemBatchesParams) error {
	p, err := httpserver.PageRequest(params.Page, params.Size)
	if err != nil {
		return err
	}
	f := domain.RedeemBatchFilter{ProductID: value(params.ProductId)}
	for _, v := range value(params.Status) {
		f.Status = append(f.Status, domain.RedeemBatchStatus(v))
	}
	r, err := h.service.ListRedeemBatches(c.Request().Context(), f, p)
	if err != nil {
		return err
	}
	resp := oapi.BillingRedeemBatchPage{Items: make([]oapi.BillingRedeemBatchDetail, 0, len(r.Items)), Total: r.Total, TotalCapped: r.TotalCapped}
	for _, v := range r.Items {
		resp.Items = append(resp.Items, toRedeemBatchDetail(v))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) CreateBillingRedeemBatch(c *echo.Context, params oapi.CreateBillingRedeemBatchParams) error {
	var req oapi.BillingRedeemBatchCreateRequest
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	staff, err := httpserver.StaffSessionFrom(c)
	if err != nil {
		return err
	}
	batch, codes, err := h.service.CreateRedeemBatch(c.Request().Context(), domain.RedeemBatchInput{
		Name: req.Name, Purpose: domain.RedeemPurpose(req.Purpose), ProductID: strings.ToLower(req.ProductId), Quantity: value(req.Quantity),
		CodeCount: req.CodeCount, OncePerUser: req.OncePerUser, StartsAt: req.StartsAt, ExpiresAt: req.ExpiresAt,
		SettlePriceCents: value(req.SettlePriceCents), SettleCurrency: value(req.SettleCurrency), StaffID: staff.StaffID,
		IdempotencyKey: string(params.IdempotencyKey),
	})
	if err != nil {
		return err
	}
	detail, err := h.service.RedeemBatchDetail(c.Request().Context(), batch.ID)
	if err != nil {
		return err
	}
	converted := toRedeemBatchDetail(detail)
	resp := oapi.BillingRedeemBatchCreateResponse{Batch: converted.Batch, Stats: converted.Stats, CodesUnavailable: codes == nil}
	if codes != nil {
		resp.Codes = &codes
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) GetBillingRedeemBatch(c *echo.Context, id oapi.ID) error {
	v, err := h.service.RedeemBatchDetail(c.Request().Context(), id.String())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toRedeemBatchDetail(v))
}

func (h *Handler) VoidBillingRedeemBatch(c *echo.Context, id oapi.ID) error {
	var req oapi.BillingRedeemVoidRequest
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	staff, err := httpserver.StaffSessionFrom(c)
	if err != nil {
		return err
	}
	if err := h.service.VoidRedeemBatch(c.Request().Context(), id.String(), req.Revoke, staff.StaffID, req.Reason); err != nil {
		return err
	}
	return c.NoContent(http.StatusAccepted)
}

func (h *Handler) LookupBillingRedeemCode(c *echo.Context) error {
	var req oapi.BillingRedeemLookupRequest
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	v, err := h.service.LookupRedeemCode(c.Request().Context(), req.Code)
	if err != nil {
		return err
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, toRedeemCode(v))
}

func (h *Handler) VoidBillingRedeemCode(c *echo.Context, hash string) error {
	var req oapi.BillingRedeemVoidRequest
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	staff, err := httpserver.StaffSessionFrom(c)
	if err != nil {
		return err
	}
	if err := h.service.VoidRedeemCodeByHash(c.Request().Context(), hash, req.Revoke, staff.StaffID, req.Reason); err != nil {
		return err
	}
	return c.NoContent(http.StatusNoContent)
}
