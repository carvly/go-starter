package adminapi

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/httpserver"
)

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
		UserID: strings.ToLower(req.UserId), Level: req.Level, Duration: req.Duration,
		Source: domain.AwardSource(req.Source), StaffID: staff.StaffID, Reason: req.Reason, IdempotencyKey: string(params.IdempotencyKey),
	})
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toAward(domain.AwardRecord{Award: v}))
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

func (h *Handler) GetBillingUserMembership(c *echo.Context, id oapi.ID) error {
	v, err := h.service.Membership(c.Request().Context(), id.String())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toMembership(v))
}

func (h *Handler) ListBillingUserSegments(c *echo.Context, id oapi.ID, params oapi.ListBillingUserSegmentsParams) error {
	p, err := httpserver.PageRequest(params.Page, params.Size)
	if err != nil {
		return err
	}
	r, err := h.service.UserSegments(c.Request().Context(), id.String(), p)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, oapi.BillingSegmentPage{Items: toSegments(r.Items), Total: r.Total, TotalCapped: r.TotalCapped})
}

func (h *Handler) ListBillingUserMembershipChanges(c *echo.Context, id oapi.ID, params oapi.ListBillingUserMembershipChangesParams) error {
	p, err := httpserver.PageRequest(params.Page, params.Size)
	if err != nil {
		return err
	}
	r, err := h.service.UserMembershipChanges(c.Request().Context(), id.String(), p)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, oapi.BillingMembershipChangePage{Items: toChanges(r.Items), Total: r.Total, TotalCapped: r.TotalCapped})
}
