package adminapi

import (
	"net/http"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
)

func (h *Handler) ListBillingTrials(c *echo.Context) error {
	ctx := c.Request().Context()
	trials, err := h.service.Trials(ctx)
	if err != nil {
		return err
	}
	ids := make([]string, len(trials))
	for i, v := range trials {
		ids[i] = v.ID
	}
	claims, err := h.service.TrialClaims(ctx, ids)
	if err != nil {
		return err
	}
	contents, err := h.service.TrialContents(ctx, trials)
	if err != nil {
		return err
	}
	resp := oapi.BillingTrialList{Items: make([]oapi.BillingTrial, 0, len(trials))}
	for _, v := range trials {
		resp.Items = append(resp.Items, toTrial(v, contents[v.ProductID], claims[v.ID]))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) CreateBillingTrial(c *echo.Context) error {
	var req oapi.BillingTrialCreateRequest
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	v := fromTrialInput(req)
	return h.respondTrial(c, func() (*domain.Trial, error) { return v, h.service.CreateTrial(c.Request().Context(), v) })
}

func (h *Handler) GetBillingTrial(c *echo.Context, id oapi.ID) error {
	return h.respondTrial(c, func() (*domain.Trial, error) { return h.service.GetTrial(c.Request().Context(), id.String()) })
}

func (h *Handler) UpdateBillingTrial(c *echo.Context, id oapi.ID) error {
	var req oapi.BillingTrialUpdateRequest
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	v := fromTrialInput(oapi.BillingTrialInput{ProductId: req.ProductId, Duration: req.Duration, Conditions: req.Conditions, Status: req.Status})
	v.ID, v.Version = id.String(), req.Version
	return h.respondTrial(c, func() (*domain.Trial, error) { return v, h.service.UpdateTrial(c.Request().Context(), v) })
}

// respondTrial 返回 load 得到的试用，带内容商品和领取人数。
func (h *Handler) respondTrial(c *echo.Context, load func() (*domain.Trial, error)) error {
	v, err := load()
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	claims, err := h.service.TrialClaims(ctx, []string{v.ID})
	if err != nil {
		return err
	}
	contents, err := h.service.TrialContents(ctx, []*domain.Trial{v})
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toTrial(v, contents[v.ProductID], claims[v.ID]))
}

func fromTrialInput(in oapi.BillingTrialInput) *domain.Trial {
	return &domain.Trial{
		ProductID: in.ProductId, Duration: in.Duration, Conditions: fromConditions(&in.Conditions), Status: domain.TrialStatus(in.Status),
	}
}

// toTrial 带上内容商品的级别、名称和状态；内容商品不存在时（不该发生，商品不能删除）这三项为零值。
func toTrial(v *domain.Trial, content *domain.Product, claimed int64) oapi.BillingTrial {
	out := oapi.BillingTrial{
		Id: v.ID, TierGroup: v.TierGroup, ProductId: v.ProductID, Duration: v.Duration, Conditions: toConditions(v.Conditions),
		Status: oapi.BillingTrialStatus(v.Status), ClaimedCount: claimed, Version: v.Version, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
	if content != nil {
		_, out.Level, _ = content.Tier()
		out.ProductTitle, out.ProductStatus = content.Title, oapi.BillingProductStatus(content.Status)
	}
	return out
}
