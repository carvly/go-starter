package adminapi

import (
	"net/http"

	"github.com/labstack/echo/v5"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/httpserver"
)

func (h *Handler) ListBillingIssues(c *echo.Context, params oapi.ListBillingIssuesParams) error {
	p, err := httpserver.PageRequest(params.Page, params.Size)
	if err != nil {
		return err
	}
	f := domain.IssueFilter{Status: []domain.IssueStatus{domain.IssueOpen}}
	if params.Status != nil {
		f.Status = nil
		for _, v := range *params.Status {
			f.Status = append(f.Status, domain.IssueStatus(v))
		}
	}
	for _, v := range value(params.Kind) {
		f.Kind = append(f.Kind, domain.IssueKind(v))
	}
	r, err := h.service.PageIssues(c.Request().Context(), f, p)
	if err != nil {
		return err
	}
	one, _ := page.New(1, 1)
	stuck, err := h.service.ListNotifications(c.Request().Context(), domain.NotificationFilter{Stuck: true}, one)
	if err != nil {
		return err
	}
	resp := oapi.BillingIssuePage{Items: make([]oapi.BillingIssue, 0, len(r.Items)), Total: r.Total, TotalCapped: r.TotalCapped, StuckNotifications: stuck.Total}
	for _, v := range r.Items {
		resp.Items = append(resp.Items, toIssue(v))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) ResolveBillingIssue(c *echo.Context, id oapi.ID) error {
	var req oapi.BillingIssueResolveRequest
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
	if err := h.service.ResolveIssue(c.Request().Context(), id.String(), staff.StaffID, req.Resolution); err != nil {
		return err
	}
	return c.NoContent(http.StatusNoContent)
}
