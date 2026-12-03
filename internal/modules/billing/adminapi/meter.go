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
	resp := oapi.BillingMeterList{Items: make([]oapi.BillingMeter, 0, len(items))}
	for _, v := range items {
		resp.Items = append(resp.Items, toMeter(v))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) GetBillingGrantKeys(c *echo.Context) error {
	keys, err := h.service.GrantKeys(c.Request().Context())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, oapi.BillingGrantKeys{QuotaKeys: nonNil(keys.QuotaKeys), TierGroups: nonNil(keys.TierGroups)})
}

func (h *Handler) CreateBillingMeter(c *echo.Context) error {
	var req oapi.BillingMeterCreateRequest
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	v := &domain.Meter{Code: req.Code, Name: req.Name, Unit: req.Unit, QuotaKey: req.QuotaKey, TierGroup: value(req.TierGroup)}
	if err := h.service.CreateMeter(c.Request().Context(), v); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toMeter(v))
}

func (h *Handler) GetBillingMeter(c *echo.Context, code string) error {
	v, err := h.service.GetMeter(c.Request().Context(), code)
	if err != nil {
		return err
	}
	rates, err := h.service.Rates(c.Request().Context(), code)
	if err != nil {
		return err
	}
	resp := oapi.BillingMeterDetail{
		Code: v.Code, Name: v.Name, Unit: v.Unit, QuotaKey: v.QuotaKey, TierGroup: nonEmpty(v.TierGroup),
		Version: v.Version, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt, Rates: make([]oapi.BillingRate, 0, len(rates)),
	}
	for _, r := range rates {
		resp.Rates = append(resp.Rates, toRate(r))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) UpdateBillingMeter(c *echo.Context, code string) error {
	var req oapi.BillingMeterUpdateRequest
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	v := &domain.Meter{Code: code, Name: req.Name, Unit: req.Unit, Version: req.Version}
	if err := h.service.UpdateMeter(c.Request().Context(), v); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toMeter(v))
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
