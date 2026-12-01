package adminapi

import (
	"net/http"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/httpserver"
)

func (h *Handler) ListBillingNotifications(c *echo.Context, params oapi.ListBillingNotificationsParams) error {
	p, err := httpserver.PageRequest(params.Page, params.Size)
	if err != nil {
		return err
	}
	f := domain.NotificationFilter{OrderNumber: value(params.OrderNumber), Stuck: value(params.Stuck)}
	if params.Channel != nil && *params.Channel != "" {
		f.Channel = []string{*params.Channel}
	}
	for _, v := range value(params.Status) {
		f.Status = append(f.Status, domain.NotificationStatus(v))
	}
	r, err := h.service.ListNotifications(c.Request().Context(), f, p)
	if err != nil {
		return err
	}
	resp := oapi.BillingNotificationPage{Items: make([]oapi.BillingNotification, 0, len(r.Items)), Total: r.Total, TotalCapped: r.TotalCapped}
	for _, v := range r.Items {
		resp.Items = append(resp.Items, toNotification(v))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) GetBillingNotification(c *echo.Context, id oapi.ID) error {
	v, err := h.service.GetNotification(c.Request().Context(), id.String())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toNotification(v))
}

func (h *Handler) RetryBillingNotification(c *echo.Context, id oapi.ID) error {
	if err := h.service.RetryNotification(c.Request().Context(), id.String()); err != nil {
		return err
	}
	return c.NoContent(http.StatusAccepted)
}
