package adminapi

import (
	"maps"
	"slices"
	"strings"

	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
)

func fromPromotionInput(in oapi.BillingPromotionInput) *domain.Promotion {
	p := &domain.Promotion{
		Name: in.Name, Code: value(in.Code), ProductIDs: slices.Clone(in.ProductIds), TotalLimit: in.TotalLimit,
		OncePerUser: in.OncePerUser, StartsAt: in.StartsAt, EndsAt: in.EndsAt, Status: domain.PromotionStatus(in.Status),
		Discount: domain.Discount{Type: domain.DiscountType(in.Discount.Type), Percent: value(in.Discount.Percent), Amounts: map[string]int64{}},
		Conditions: domain.PromotionConditions{
			Platforms: value(in.Conditions.Platforms), Regions: value(in.Conditions.Regions), Rules: value(in.Conditions.Rules),
			UserIDs: value(in.Conditions.UserIds),
		},
	}
	for i := range p.ProductIDs {
		p.ProductIDs[i] = strings.ToLower(p.ProductIDs[i])
	}
	for i := range p.Conditions.UserIDs {
		p.Conditions.UserIDs[i] = strings.ToLower(p.Conditions.UserIDs[i])
	}
	for _, amount := range value(in.Discount.Amounts) {
		p.Discount.Amounts[amount.Currency] = amount.AmountCents
	}
	if in.Bonus != nil {
		p.Bonus = &domain.Bonus{Key: in.Bonus.Key, Amount: in.Bonus.Amount, ValidFor: value(in.Bonus.ValidFor)}
	}
	if in.Conditions.MinTier != nil {
		p.Conditions.MinTier = &domain.Requirement{Group: in.Conditions.MinTier.Group, MinTierLevel: in.Conditions.MinTier.MinTierLevel}
	}
	return p
}

func toPromotion(v *domain.Promotion) oapi.BillingPromotion {
	out := oapi.BillingPromotion{
		Id: v.ID, Name: v.Name, Code: nonEmpty(v.Code), ProductIds: slices.Clone(v.ProductIDs), TotalLimit: v.TotalLimit, Used: v.Used,
		OncePerUser: v.OncePerUser, StartsAt: v.StartsAt, EndsAt: v.EndsAt, Status: oapi.BillingPromotionStatus(v.Status),
		Version: v.Version, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
		Discount: oapi.BillingDiscount{Type: oapi.BillingDiscountType(v.Discount.Type), Percent: nonZero(v.Discount.Percent)},
		Conditions: oapi.BillingPromotionConditions{
			Platforms: slicePtr(v.Conditions.Platforms), Regions: slicePtr(v.Conditions.Regions), Rules: slicePtr(v.Conditions.Rules), UserIds: slicePtr(v.Conditions.UserIDs),
		},
	}
	for _, currency := range slices.Sorted(maps.Keys(v.Discount.Amounts)) {
		amounts := value(out.Discount.Amounts)
		amounts = append(amounts, oapi.BillingPrice{Currency: currency, AmountCents: v.Discount.Amounts[currency]})
		out.Discount.Amounts = &amounts
	}
	if v.Bonus != nil {
		out.Bonus = &oapi.BillingBonus{Key: v.Bonus.Key, Amount: v.Bonus.Amount, ValidFor: nonEmpty(v.Bonus.ValidFor)}
	}
	if v.Conditions.MinTier != nil {
		out.Conditions.MinTier = &oapi.BillingRequirement{Group: v.Conditions.MinTier.Group, MinTierLevel: v.Conditions.MinTier.MinTierLevel}
	}
	return out
}

func nonZero[T ~int64](v T) *T {
	if v == 0 {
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
		Id: v.ID, Name: v.Name, Purpose: oapi.BillingRedeemPurpose(v.Purpose), ProductId: v.ProductID, Quantity: v.Quantity,
		CodeCount: v.CodeCount, OncePerUser: v.OncePerUser, StartsAt: v.StartsAt, ExpiresAt: v.ExpiresAt,
		SettlePriceCents: v.SettlePriceCents, SettleCurrency: v.SettleCurrency, Status: oapi.BillingRedeemBatchStatus(v.Status),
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
