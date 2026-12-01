package adminapi

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/httpserver"
)

func (h *Handler) GetBillingUserEntitlements(c *echo.Context, id oapi.ID) error {
	v, err := h.service.UserEntitlementDetail(c.Request().Context(), id.String())
	if err != nil {
		return err
	}
	resp := oapi.BillingUserEntitlements{Segments: make([]oapi.BillingSegment, 0, len(v.Segments)), ReclaimLogs: make([]oapi.BillingReclaimLog, 0, len(v.ReclaimLogs))}
	for _, s := range v.Segments {
		resp.Segments = append(resp.Segments, toSegment(s))
	}
	for _, log := range v.ReclaimLogs {
		resp.ReclaimLogs = append(resp.ReclaimLogs, toReclaimLog(log))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) GetBillingUserQuota(c *echo.Context, id oapi.ID) error {
	v, err := h.service.UserQuota(c.Request().Context(), id.String())
	if err != nil {
		return err
	}
	resp := oapi.BillingUserQuota{
		Balances: make([]oapi.BillingQuotaBalance, 0, len(v.Balances)), Allowances: make([]oapi.BillingAllowance, 0, len(v.Allowances)),
		Debts: make([]oapi.BillingDebt, 0, len(v.Debts)),
	}
	for _, b := range v.Balances {
		resp.Balances = append(resp.Balances, toBalance(b))
	}
	for _, a := range v.Allowances {
		resp.Allowances = append(resp.Allowances, toAllowance(a))
	}
	for _, d := range v.Debts {
		resp.Debts = append(resp.Debts, toDebt(d))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) ListBillingUserBuckets(c *echo.Context, id oapi.ID, params oapi.ListBillingUserBucketsParams) error {
	p, err := httpserver.PageRequest(params.Page, params.Size)
	if err != nil {
		return err
	}
	remainingOnly := true
	if params.RemainingOnly != nil {
		remainingOnly = *params.RemainingOnly
	}
	r, err := h.service.UserBuckets(c.Request().Context(), id.String(), remainingOnly, p)
	if err != nil {
		return err
	}
	resp := oapi.BillingBucketPage{Items: make([]oapi.BillingBucket, 0, len(r.Items)), Total: r.Total, TotalCapped: r.TotalCapped}
	for _, b := range r.Items {
		resp.Items = append(resp.Items, toBucket(b))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) ListBillingUserUsages(c *echo.Context, id oapi.ID, params oapi.ListBillingUserUsagesParams) error {
	items, next, err := h.service.Usages(c.Request().Context(), id.String(), value(params.Cursor), value(params.Limit))
	if err != nil {
		return err
	}
	resp := oapi.BillingUsagePage{Items: make([]oapi.BillingUsage, 0, len(items)), NextCursor: nonEmpty(next)}
	for _, v := range items {
		resp.Items = append(resp.Items, toUsage(v))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) ListBillingUserAwards(c *echo.Context, id oapi.ID, params oapi.ListBillingUserAwardsParams) error {
	p, err := httpserver.PageRequest(params.Page, params.Size)
	if err != nil {
		return err
	}
	r, err := h.service.Awards(c.Request().Context(), id.String(), p)
	if err != nil {
		return err
	}
	resp := oapi.BillingAwardPage{Items: make([]oapi.BillingAward, 0, len(r.Items)), Total: r.Total, TotalCapped: r.TotalCapped}
	for _, a := range r.Items {
		resp.Items = append(resp.Items, toAward(a))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) RevokeBillingBucket(c *echo.Context, id oapi.ID) error {
	var req oapi.BillingRevokeRequest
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
	v, err := h.service.RevokeBucket(c.Request().Context(), id.String(), staff.StaffID, req.Reason)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toBucket(v))
}

func (h *Handler) CreateBillingAward(c *echo.Context, params oapi.CreateBillingAwardParams) error {
	var req oapi.BillingAwardCreateRequest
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
	v, err := h.service.GrantAward(c.Request().Context(), domain.AwardInput{
		UserID: strings.ToLower(req.UserId), ProductID: strings.ToLower(req.ProductId), Quantity: value(req.Quantity),
		Source: domain.AwardSource(req.Source), StaffID: staff.StaffID, Reason: req.Reason, IdempotencyKey: string(params.IdempotencyKey),
	})
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toAward(v))
}

func (h *Handler) RevokeBillingAward(c *echo.Context, id oapi.ID) error {
	var req oapi.BillingRevokeRequest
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
	if err := h.service.RevokeAward(c.Request().Context(), id.String(), staff.StaffID, req.Reason); err != nil {
		return err
	}
	return c.NoContent(http.StatusNoContent)
}
