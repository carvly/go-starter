package adminapi

import (
	"net/http"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
)

func (h *Handler) ListBillingMeters(c *echo.Context) error {
	items, err := h.service.ListMeters(c.Request().Context())
	if err != nil {
		return err
	}
	resp := oapi.BillingMeterList{Items: make([]oapi.BillingMeterSummary, 0, len(items))}
	for _, v := range items {
		rates := make([]oapi.BillingRate, 0, len(v.CurrentRates))
		for _, r := range v.CurrentRates {
			rates = append(rates, toRate(r))
		}
		resp.Items = append(resp.Items, oapi.BillingMeterSummary{Code: v.Name, CurrentRates: rates})
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) GetBillingMeter(c *echo.Context, code string) error {
	rates, err := h.service.Rates(c.Request().Context(), code)
	if err != nil {
		return err
	}
	resp := oapi.BillingMeterDetail{Code: code, Rates: make([]oapi.BillingRate, 0, len(rates))}
	for _, r := range rates {
		resp.Rates = append(resp.Rates, toRate(r))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) ListBillingMeterRates(c *echo.Context, code string) error {
	items, err := h.service.Rates(c.Request().Context(), code)
	if err != nil {
		return err
	}
	resp := oapi.BillingRateList{Items: make([]oapi.BillingRate, 0, len(items))}
	for _, v := range items {
		resp.Items = append(resp.Items, toRate(v))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) CreateBillingMeterRate(c *echo.Context, code string) error {
	var req oapi.BillingRateCreateRequest
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	v := &domain.Rate{MeterCode: code, TierLevel: req.TierLevel, Credits: req.Credits, PerUnits: req.PerUnits, EffectiveFrom: value(req.EffectiveFrom)}
	if err := h.service.CreateRate(c.Request().Context(), v); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toRate(v))
}

// nonNil 让空列表编码成 []，不是 null。
func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}
