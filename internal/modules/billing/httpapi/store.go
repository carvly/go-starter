package httpapi

import (
	"net/http"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/httpapi/oapi"
	"app.local/internal/platform/httpserver"
)

func (h *Handler) SubmitBillingPurchase(c *echo.Context, channel oapi.SubmitBillingPurchaseParamsChannel) error {
	session, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	var body oapi.SubmitBillingPurchaseRequest
	if err := c.Bind(&body); err != nil {
		return err
	}
	if err := c.Validate(&body); err != nil {
		return err
	}
	o, subscription, err := h.service.SubmitPurchase(c.Request().Context(), session.UserID, string(channel), body.SignedTransaction)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, oapi.BillingPurchase{Order: order(o), Subscription: h.subscriptionForAPI(subscription)})
}

func (h *Handler) ListBillingSubscriptions(c *echo.Context, params oapi.ListBillingSubscriptionsParams) error {
	session, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	items, next, err := h.service.Subscriptions(c.Request().Context(), session.UserID, deref(params.Cursor), deref(params.Limit))
	if err != nil {
		return err
	}
	out := oapi.BillingSubscriptionList{Items: []oapi.BillingSubscription{}, NextCursor: optional(next)}
	for _, item := range items {
		out.Items = append(out.Items, h.subscriptionForAPI(item))
	}
	return c.JSON(http.StatusOK, out)
}

func (h *Handler) GetBillingSubscription(c *echo.Context, id oapi.ID) error {
	session, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	subscription, err := h.service.Subscription(c.Request().Context(), session.UserID, id.String())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, h.subscriptionForAPI(subscription))
}

func (h *Handler) subscriptionForAPI(v *domain.Subscription) oapi.BillingSubscription {
	return oapi.BillingSubscription{
		Id: v.ID, ProductCode: v.ProductCode, Channel: oapi.BillingChannel(v.Channel), Status: oapi.BillingSubscriptionStatus(v.Status),
		AutoRenew: v.AutoRenew, CurrentPeriodStart: v.CurrentPeriodStart, CurrentPeriodEnd: v.CurrentPeriodEnd,
		GraceUntil: v.GraceUntil, PendingProductCode: optional(v.PendingProductCode),
		Ownership: oapi.BillingSubscriptionOwnership(v.Ownership), Sandbox: v.Sandbox,
		ManageUrl: h.service.SubscriptionManageURL(v), CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
}
