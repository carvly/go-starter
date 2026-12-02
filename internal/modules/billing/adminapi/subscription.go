package adminapi

import (
	"net/http"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/httpserver"
)

func (h *Handler) ListBillingSubscriptions(c *echo.Context, params oapi.ListBillingSubscriptionsParams) error {
	p, err := httpserver.PageRequest(params.Page, params.Size)
	if err != nil {
		return err
	}
	filter := domain.SubscriptionFilter{Channel: value(params.Channel), AutoRenew: params.AutoRenew,
		ExpiresAtFrom: params.ExpiresAtFrom, ExpiresAtTo: params.ExpiresAtTo}
	if params.UserId != nil {
		filter.UserID = params.UserId.String()
	}
	if params.Status != nil {
		for _, status := range *params.Status {
			filter.Status = append(filter.Status, domain.SubscriptionStatus(status))
		}
	}
	result, err := h.service.ListSubscriptions(c.Request().Context(), filter, p)
	if err != nil {
		return err
	}
	out := oapi.BillingSubscriptionPage{Items: []oapi.BillingSubscription{}, Total: result.Total, TotalCapped: result.TotalCapped}
	for _, item := range result.Items {
		out.Items = append(out.Items, toSubscription(item))
	}
	return c.JSON(http.StatusOK, out)
}

func (h *Handler) GetBillingSubscription(c *echo.Context, id oapi.ID) error {
	detail, err := h.service.SubscriptionDetail(c.Request().Context(), id.String())
	if err != nil {
		return err
	}
	out := oapi.BillingSubscriptionDetail{Subscription: toSubscription(detail.Subscription), Orders: []oapi.BillingOrder{}, Revocations: []oapi.BillingStoreRevocation{},
		Notifications: []oapi.BillingNotification{}, Issues: []oapi.BillingIssue{}, Segments: []oapi.BillingSegment{},
		Allowances: []oapi.BillingAllowance{}, Buckets: []oapi.BillingBucket{}, ReclaimLogs: []oapi.BillingReclaimLog{}}
	for _, item := range detail.Orders {
		out.Orders = append(out.Orders, toOrder(item))
	}
	for _, item := range detail.Revocations {
		out.Revocations = append(out.Revocations, oapi.BillingStoreRevocation{Id: item.ID, OrderId: item.OrderID, UserId: item.UserID,
			Channel: item.Channel, TransactionId: item.TransactionID, ObservedAt: item.ObservedAt, RevokedAt: item.RevokedAt,
			CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt})
	}
	for _, item := range detail.Notifications {
		out.Notifications = append(out.Notifications, toNotification(item))
	}
	for _, item := range detail.Issues {
		out.Issues = append(out.Issues, toIssue(item))
	}
	for _, item := range detail.Segments {
		out.Segments = append(out.Segments, toSegment(item))
	}
	for _, item := range detail.Allowances {
		out.Allowances = append(out.Allowances, toAllowance(item))
	}
	for _, item := range detail.Buckets {
		out.Buckets = append(out.Buckets, toBucket(item))
	}
	for _, item := range detail.ReclaimLogs {
		out.ReclaimLogs = append(out.ReclaimLogs, toReclaimLog(item))
	}
	return c.JSON(http.StatusOK, out)
}

func (h *Handler) SyncBillingSubscription(c *echo.Context, id oapi.ID) error {
	if err := h.service.EnqueueSubscriptionSync(c.Request().Context(), id.String()); err != nil {
		return err
	}
	return c.NoContent(http.StatusAccepted)
}

func toSubscription(v *domain.Subscription) oapi.BillingSubscription {
	return oapi.BillingSubscription{
		Id: v.ID, UserId: v.UserID, ProductId: v.ProductID, ProductCode: v.ProductCode, TierGroup: v.TierGroup,
		Channel: v.Channel, ChannelApp: v.ChannelApp, ChannelRef: v.ChannelRef, ChannelGroup: v.ChannelGroup,
		Status: oapi.BillingSubscriptionStatus(v.Status), AutoRenew: v.AutoRenew, Ownership: oapi.BillingOwnership(v.Ownership),
		Sandbox: v.Sandbox, CurrentTransactionId: v.CurrentTransactionID, CurrentPeriodStart: v.CurrentPeriodStart,
		CurrentPeriodEnd: v.CurrentPeriodEnd, GraceUntil: v.GraceUntil, PendingProductId: nonEmpty(v.PendingProductID),
		PendingProductCode: nonEmpty(v.PendingProductCode), ObservedAt: v.ObservedAt, ChannelRevokedAt: v.ChannelRevokedAt,
		NextSyncAt: v.NextSyncAt, SyncedAt: v.SyncedAt, SyncError: v.SyncError, EndedAt: v.EndedAt,
		CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
}
