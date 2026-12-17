package adminapi

import (
	"encoding/json"
	"time"

	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
)

func toOrder(v *domain.Order) oapi.BillingOrder {
	return oapi.BillingOrder{
		Id: v.ID, Number: v.Number(), UserId: v.UserID, ProductId: v.ProductID, ProductCode: v.ProductCode, ListingId: v.ListingID,
		Kind: oapi.BillingOrderKind(v.Kind), Channel: v.Channel, ChannelApp: v.ChannelApp, Quantity: v.Quantity,
		ListAmountCents: v.ListAmountCents, AmountCents: v.AmountCents, PromotionId: nonEmpty(v.PromotionID), PromotionCode: nonEmpty(v.PromotionCode),
		DiscountCents: v.DiscountCents, RefundedCents: v.RefundedCents, Currency: v.Currency, Status: oapi.BillingOrderStatus(v.Status),
		ChannelTxnId: v.ChannelTxnID, PaymentScene: v.PaymentScene, Origin: oapi.BillingOrderOrigin(v.Origin),
		SubscriptionId: nonEmpty(v.SubscriptionID), PeriodStart: v.PeriodStart, PeriodEnd: v.PeriodEnd,
		Ownership: oapi.BillingOwnership(v.Ownership), Sandbox: v.Sandbox, AmountKnown: v.AmountKnown,
		Fulfillment: toFulfillment(v.Fulfillment), DeliveryConfirmedAt: v.DeliveryConfirmedAt, Payer: nonEmpty(v.Payer),
		ClientPlatform: v.ClientPlatform, ClientVersion: v.ClientVersion,
		ExpiresAt: v.ExpiresAt, PaidAt: v.PaidAt, ClosedAt: v.ClosedAt, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
}

func toFulfillment(f domain.Fulfillment) *oapi.BillingOrderFulfillment {
	if f == domain.FulfillmentNone {
		return nil
	}
	v := oapi.BillingOrderFulfillment(f)
	return &v
}

func toRefund(v *domain.Refund) oapi.BillingRefund {
	return oapi.BillingRefund{
		Id: v.ID, Number: v.Number(), OrderId: v.OrderID, UserId: v.UserID, Channel: v.Channel, AmountCents: v.AmountCents,
		Currency: v.Currency, Status: oapi.BillingRefundStatus(v.Status), Initiator: oapi.BillingRefundInitiator(v.Initiator),
		StaffId: nonEmpty(v.StaffID), Reason: v.Reason, Note: v.Note, ChannelRefundId: v.ChannelRefundID, Failure: v.Failure,
		AmountKnown: v.AmountKnown, RevokesAccess: v.RevokesAccess, ObservedAt: v.ObservedAt, ReversedAt: v.ReversedAt,
		SucceededAt: v.SucceededAt, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
}

func toIssue(v *domain.Issue) oapi.BillingIssue {
	return oapi.BillingIssue{
		Id: v.ID, Kind: oapi.BillingIssueKind(v.Kind), UserId: v.UserID, OrderId: v.OrderID, RefundId: v.RefundID,
		NotificationId: v.NotificationID, Detail: v.Detail, Status: oapi.BillingIssueStatus(v.Status), ResolvedBy: nonEmpty(v.ResolvedBy),
		Resolution: v.Resolution, ResolvedAt: v.ResolvedAt, CreatedAt: v.CreatedAt,
	}
}

func toNotification(v *domain.ChannelNotification) oapi.BillingNotification {
	out := oapi.BillingNotification{
		Id: v.ID, Channel: v.Channel, NotificationId: v.Notification.NotificationID, OrderNumber: v.Notification.OrderNumber,
		RefundNumber: v.Notification.RefundNumber, Status: oapi.BillingNotificationStatus(v.Status), Error: v.Error,
		NotificationType: v.Notification.Type, TransactionId: v.Notification.TransactionID,
		OriginalTransactionId: v.Notification.OriginalTransactionID, StoreEvent: storeEventForAdmin(v.Notification.StoreEvent),
		ReceivedAt: v.ReceivedAt, ProcessedAt: v.ProcessedAt,
	}
	if p := v.Notification.Payment; p != nil {
		out.Payment = &oapi.BillingPaymentResult{ChannelTxnId: p.ChannelTxnID, AmountCents: p.AmountCents, Currency: p.Currency, PaidAt: p.PaidAt}
	}
	if r := v.Notification.Refund; r != nil {
		out.Refund = &oapi.BillingChannelRefund{
			State: oapi.BillingChannelRefundState(r.State), ChannelRefundId: r.ChannelRefundID, AmountCents: r.AmountCents,
			SucceededAt: r.SucceededAt, Reason: r.Reason,
		}
	}
	return out
}

func storeEventForAdmin(event *domain.StoreEvent) *map[string]interface{} {
	if event == nil {
		return nil
	}
	data, _ := json.Marshal(event)
	var out map[string]interface{}
	_ = json.Unmarshal(data, &out)
	return &out
}

func toSegment(v *domain.Segment) oapi.BillingSegment {
	return oapi.BillingSegment{
		Id: v.ID, UserId: v.UserID, Level: v.Level, SourceType: oapi.BillingSourceType(v.SourceType), SourceId: v.SourceID,
		TermId: nonEmpty(v.TermID), ProductId: nonEmpty(v.ProductID), StartsAt: v.StartsAt, EndsAt: v.EndsAt, CreatedAt: v.CreatedAt,
	}
}

func toSegments(vs []*domain.Segment) []oapi.BillingSegment {
	out := make([]oapi.BillingSegment, 0, len(vs))
	for _, v := range vs {
		out = append(out, toSegment(v))
	}
	return out
}

// seconds 是剩余时长的整秒数（向下取整），给运营看；库里存的是微秒。
func seconds(d *time.Duration) *int64 {
	if d == nil {
		return nil
	}
	s := int64(*d / time.Second)
	return &s
}

// toTerm 输出一份时长；remaining 是由时段推导出的现在的剩余（不是库里存下的值）。
func toTerm(v *domain.Term, remaining *time.Duration) oapi.BillingTerm {
	return oapi.BillingTerm{
		Id: v.ID, UserId: v.UserID, Level: v.Level, SourceType: oapi.BillingSourceType(v.SourceType), SourceId: v.SourceID,
		GrantedAt: v.GrantedAt, Duration: v.Duration, Count: v.Count, RemainingSeconds: seconds(remaining),
		RevokedAt: v.RevokedAt, CreatedAt: v.CreatedAt,
	}
}

func toPosition(v domain.TermPosition) oapi.BillingTermPosition {
	return oapi.BillingTermPosition{StartsAt: v.StartsAt, EndsAt: v.EndsAt, RemainingSeconds: seconds(v.Remaining)}
}

func toChanges(vs []*domain.MembershipChange) []oapi.BillingMembershipChange {
	out := make([]oapi.BillingMembershipChange, 0, len(vs))
	for _, v := range vs {
		out = append(out, oapi.BillingMembershipChange{
			Id: v.ID, UserId: v.UserID, TermId: v.TermID, SourceType: oapi.BillingSourceType(v.SourceType), SourceId: v.SourceID,
			Level: v.Level, Kind: oapi.BillingChangeKind(v.Kind), Cause: oapi.BillingChangeCause(v.Cause), CauseId: v.CauseID,
			Before: toPosition(v.Before), After: toPosition(v.After), CreatedAt: v.CreatedAt,
		})
	}
	return out
}

func toMembership(v *domain.Membership) oapi.BillingMembership {
	out := oapi.BillingMembership{
		Level: v.Level, ValidUntil: v.ValidUntil, Current: toSegments(v.Current),
		Queued: make([]oapi.BillingQueuedTerm, 0, len(v.Queued)), Subscriptions: make([]oapi.BillingSubscription, 0, len(v.Subscriptions)),
	}
	for _, q := range v.Queued {
		out.Queued = append(out.Queued, oapi.BillingQueuedTerm{
			Term: toTerm(q.Term, q.Remaining), StartsAt: q.StartsAt, EndsAt: q.EndsAt, WaitingFor: oapi.BillingWaitingFor(q.WaitingFor),
		})
	}
	for _, s := range v.Subscriptions {
		out.Subscriptions = append(out.Subscriptions, toSubscription(s))
	}
	return out
}

func toAward(v domain.AwardRecord) oapi.BillingAward {
	return oapi.BillingAward{UsedUp: v.UsedUp,
		Id: v.ID, UserId: v.UserID, Source: oapi.BillingAwardSource(v.Source), SourceRef: v.SourceRef, Level: v.Level,
		Duration: v.Duration, StaffId: nonEmpty(v.StaffID), Reason: v.Reason, IdempotencyKey: v.IdempotencyKey,
		RevokedAt: v.RevokedAt, RevokedBy: nonEmpty(v.RevokedBy), RevokeReason: v.RevokeReason, CreatedAt: v.CreatedAt,
	}
}
