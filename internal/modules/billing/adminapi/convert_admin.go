package adminapi

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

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
		ClientPlatform: v.ClientPlatform, ClientVersion: v.ClientVersion,
		ExpiresAt: v.ExpiresAt, PaidAt: v.PaidAt, ClosedAt: v.ClosedAt, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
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
		Id: v.ID, UserId: v.UserID, Type: oapi.BillingEntitlementType(v.Type), Name: v.Name, Level: v.Level,
		SourceType: oapi.BillingSourceType(v.SourceType), SourceId: v.SourceID, ProductId: v.ProductID, CardId: nonEmpty(v.CardID),
		StartsAt: v.StartsAt, EndsAt: v.EndsAt, CreatedAt: v.CreatedAt,
	}
}

func toAllowance(v *domain.Allowance) oapi.BillingAllowance {
	return oapi.BillingAllowance{
		Id: v.ID, UserId: v.UserID, Key: v.Key, Amount: v.Amount, Per: v.Per, SourceType: oapi.BillingSourceType(v.SourceType),
		SourceId: v.SourceID, CardId: nonEmpty(v.CardID), AnchorAt: v.AnchorAt, Issued: v.Issued, NextAt: v.NextAt,
		EndsAt: v.EndsAt, Suspended: v.Suspended, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
}

func toBucket(v *domain.Bucket) oapi.BillingBucket {
	return oapi.BillingBucket{
		Id: v.ID, UserId: v.UserID, Key: v.Key, Kind: oapi.BillingQuotaBucketKind(v.Kind), SourceType: oapi.BillingSourceType(v.SourceType),
		SourceId: v.SourceID, PeriodStart: v.PeriodStart, Granted: v.Granted, Remaining: v.Remaining, StartsAt: v.StartsAt,
		ExpiresAt: v.ExpiresAt, FrozenAt: v.FrozenAt, RevokedAt: v.RevokedAt, RevokedBy: nonEmpty(v.RevokedBy),
		RevokeReason: nonEmpty(v.RevokeReason), RefundId: nonEmpty(v.RefundID), CreatedAt: v.CreatedAt,
	}
}

func toUpgrade(v domain.OrderUpgrade) oapi.BillingOrderUpgrade {
	return oapi.BillingOrderUpgrade{
		OrderId: v.OrderID, CardId: v.CardID, UpgradedId: v.UpgradedID, FromProductId: v.FromProductID,
		WindowStart: v.WindowStart, WindowEnd: v.WindowEnd, Periods: v.Periods, AmountCents: v.AmountCents, CreatedAt: v.CreatedAt,
	}
}

func toReclaimLog(v *domain.ReclaimLog) oapi.BillingReclaimLog {
	out := oapi.BillingReclaimLog{
		Id: v.ID, UserId: v.UserID, SourceType: oapi.BillingSourceType(v.SourceType), SourceId: v.SourceID,
		CauseType: v.CauseType, CauseId: v.CauseID, CreatedAt: v.CreatedAt, Items: make([]oapi.BillingReclaimItem, 0, len(v.Items)),
	}
	for _, item := range v.Items {
		x := oapi.BillingReclaimItem{
			Kind: item.Kind, Id: item.ID, ReplacementId: nonEmpty(item.ReplacementID), Type: nonEmpty(item.Type), Name: nonEmpty(item.Name),
			CardId: nonEmpty(item.CardID), StartsAt: item.StartsAt, PreviousEndsAt: item.PreviousEndsAt, EndsAt: item.EndsAt,
		}
		if strings.HasPrefix(item.Kind, "bucket_") {
			x.PreviousRemaining, x.Remaining = &item.PreviousRemaining, &item.Remaining
		}
		out.Items = append(out.Items, x)
	}
	return out
}

func toAward(v *domain.Award) oapi.BillingAward {
	return oapi.BillingAward{
		Id: v.ID, UserId: v.UserID, Source: oapi.BillingAwardSource(v.Source), SourceRef: v.SourceRef, ProductId: v.ProductID,
		Quantity: v.Quantity, Duration: v.Duration, TierGroup: v.TierGroup, StaffId: nonEmpty(v.StaffID), Reason: v.Reason,
		IdempotencyKey: v.IdempotencyKey, RevokedAt: v.RevokedAt, RevokedBy: nonEmpty(v.RevokedBy), RevokeReason: v.RevokeReason, CreatedAt: v.CreatedAt,
	}
}

func toUsage(v *domain.Usage) oapi.BillingUsage {
	return oapi.BillingUsage{
		UsageId: v.UsageID, UserId: v.UserID, Key: v.Key, Meter: v.Meter, Quantity: v.Quantity, RateId: v.RateID,
		Amount: v.Amount, Overdraft: v.Overdraft, OccurredAt: v.OccurredAt, CreatedAt: v.CreatedAt,
	}
}

func toBalance(v domain.QuotaBalance) oapi.BillingQuotaBalance {
	out := oapi.BillingQuotaBalance{Key: v.Key, Total: v.Total, Debt: v.Debt, ByKind: []oapi.BillingKindAmount{}}
	for _, kind := range slices.Sorted(maps.Keys(v.ByKind)) {
		out.ByKind = append(out.ByKind, oapi.BillingKindAmount{Kind: oapi.BillingQuotaBucketKind(kind), Amount: v.ByKind[kind]})
	}
	if v.NextExpiry != nil {
		out.NextExpiry = &oapi.BillingExpiry{At: v.NextExpiry.At, Amount: v.NextExpiry.Amount}
	}
	return out
}

func toDebt(v *domain.Debt) oapi.BillingDebt {
	return oapi.BillingDebt{UsageId: v.UsageID, UserId: v.UserID, Key: v.Key, Amount: v.Amount, Remaining: v.Remaining, CreatedAt: v.CreatedAt}
}
