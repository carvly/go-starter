package adminapi

import (
	"slices"
	"strings"

	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
)

func fromPromotionInput(in oapi.BillingPromotionInput) *domain.Promotion {
	p := &domain.Promotion{
		Name: in.Name, Code: value(in.Code), ProductIDs: slices.Clone(in.ProductIds), TotalLimit: in.TotalLimit,
		OncePerUser: in.OncePerUser, StartsAt: in.StartsAt, EndsAt: in.EndsAt, Status: domain.PromotionStatus(in.Status),
		Discount:   domain.Discount{Type: domain.DiscountType(in.Discount.Type), Percent: value(in.Discount.Percent), AmountCents: value(in.Discount.AmountCents)},
		Conditions: fromConditions(&in.Conditions),
	}
	for i := range p.ProductIDs {
		p.ProductIDs[i] = strings.ToLower(p.ProductIDs[i])
	}
	return p
}

func toPromotion(v *domain.Promotion) oapi.BillingPromotion {
	out := oapi.BillingPromotion{
		Id: v.ID, Name: v.Name, Code: nonEmpty(v.Code), ProductIds: slices.Clone(v.ProductIDs), TotalLimit: v.TotalLimit, Used: v.Used,
		OncePerUser: v.OncePerUser, StartsAt: v.StartsAt, EndsAt: v.EndsAt, Status: oapi.BillingPromotionStatus(v.Status),
		Version: v.Version, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
		Discount:   oapi.BillingDiscount{Type: oapi.BillingDiscountType(v.Discount.Type), Percent: nonZero(v.Discount.Percent), AmountCents: nonZero(v.Discount.AmountCents)},
		Conditions: toConditions(v.Conditions),
	}
	return out
}

func nonZero[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}

func slicePtr[T any](v []T) *[]T {
	if len(v) == 0 {
		return nil
	}
	out := slices.Clone(v)
	return &out
}

func toRedeemBatch(v *domain.RedeemBatch) oapi.BillingRedeemBatch {
	return oapi.BillingRedeemBatch{
		Id: v.ID, Name: v.Name, Purpose: oapi.BillingRedeemPurpose(v.Purpose), Level: v.Level, Duration: v.Duration,
		CodeCount: v.CodeCount, OncePerUser: v.OncePerUser, StartsAt: v.StartsAt, ExpiresAt: v.ExpiresAt,
		SettlePriceCents: v.SettlePriceCents, Status: oapi.BillingRedeemBatchStatus(v.Status),
		CreatedBy: nonEmpty(v.CreatedBy), VoidedBy: nonEmpty(v.VoidedBy), VoidReason: nonEmpty(v.VoidReason), CreatedAt: v.CreatedAt,
	}
}

func toRedeemBatchDetail(v *domain.RedeemBatchDetail) oapi.BillingRedeemBatchDetail {
	return oapi.BillingRedeemBatchDetail{
		Batch: toRedeemBatch(v.Batch),
		Stats: oapi.BillingRedeemBatchStats{Redeemed: v.Stats.Redeemed, Voided: v.Stats.Voided, Unused: v.Stats.Unused, Revoked: v.Stats.Revoked},
	}
}

func toRedeemCode(v *domain.RedeemCode) oapi.BillingRedeemCode {
	return oapi.BillingRedeemCode{
		Hash: v.Hash, BatchId: v.BatchID, Status: oapi.BillingRedeemCodeStatus(v.Status), RedeemedBy: nonEmpty(v.RedeemedBy),
		RedeemedAt: v.RedeemedAt, AwardId: nonEmpty(v.AwardID), VoidedBy: nonEmpty(v.VoidedBy), VoidReason: v.VoidReason,
	}
}
