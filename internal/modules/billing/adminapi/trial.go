package adminapi

import (
	"net/http"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
)

func (h *Handler) GetBillingTrial(c *echo.Context) error {
	v, err := h.service.GetTrial(c.Request().Context())
	if err != nil {
		return err
	}
	return h.respondTrial(c, v)
}

func (h *Handler) SaveBillingTrial(c *echo.Context) error {
	var req oapi.BillingTrialSaveRequest
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	v := &domain.Trial{
		Enabled: req.Enabled, Level: req.Level, Duration: req.Duration, Conditions: fromConditions(&req.Conditions), Version: req.Version,
	}
	if err := h.service.SaveTrial(c.Request().Context(), v); err != nil {
		return err
	}
	return h.respondTrial(c, v)
}

// respondTrial 返回试用设置和领取人数。
func (h *Handler) respondTrial(c *echo.Context, v *domain.Trial) error {
	claimed, err := h.service.TrialClaims(c.Request().Context())
	if err != nil {
		return err
	}
	out := oapi.BillingTrial{
		Enabled: v.Enabled, Level: v.Level, Duration: v.Duration, Conditions: toConditions(v.Conditions), Version: v.Version,
		ClaimedCount: claimed,
	}
	if !v.UpdatedAt.IsZero() {
		out.UpdatedAt = &v.UpdatedAt
	}
	return c.JSON(http.StatusOK, out)
}
