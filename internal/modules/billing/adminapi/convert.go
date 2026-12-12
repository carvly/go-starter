package adminapi

import (
	"maps"
	"slices"

	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
)

func value[T any](v *T) T {
	if v == nil {
		var zero T
		return zero
	}
	return *v
}

func nonEmpty(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func fromProductInput(in oapi.BillingProductInput) *domain.Product {
	return &domain.Product{
		Code: in.Code, Kind: domain.ProductKind(in.Kind), Title: in.Title, Description: value(in.Description),
		Level: in.Level, Duration: value(in.Duration), Status: domain.ProductStatus(in.Status),
	}
}

func toProduct(v *domain.Product) oapi.BillingProduct {
	return oapi.BillingProduct{
		Id: v.ID, Code: v.Code, Kind: oapi.BillingProductKind(v.Kind), Title: v.Title, Description: nonEmpty(v.Description),
		Level: v.Level, Duration: nonEmpty(v.Duration), Status: oapi.BillingProductStatus(v.Status), Version: v.Version,
		CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
}

func toProductSummary(v *domain.Product, l domain.ListingSummary) oapi.BillingProductSummary {
	p := toProduct(v)
	return oapi.BillingProductSummary{
		Id: p.Id, Code: p.Code, Kind: p.Kind, Title: p.Title, Description: p.Description, Level: p.Level, Duration: p.Duration,
		Status: p.Status, Version: p.Version, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
		ListingCount: l.Total, OnSaleCount: l.OnSale,
	}
}

func fromListingInput(in oapi.BillingListingInput) *domain.Listing {
	l := &domain.Listing{
		Channel: in.Channel, ChannelApp: value(in.ChannelApp), PriceSource: domain.PriceSource(in.PriceSource),
		AmountCents: value(in.AmountCents), StartsAt: in.StartsAt, EndsAt: in.EndsAt, Sort: in.Sort,
		Status: domain.ListingStatus(in.Status), ExternalRef: map[string]string{}, Audience: fromConditions(&in.Audience),
	}
	for _, ref := range value(in.ExternalRef) {
		l.ExternalRef[ref.Key] = ref.Value
	}
	return l
}

func toListing(v *domain.Listing) oapi.BillingListing {
	refs := make([]oapi.BillingExternalRef, 0, len(v.ExternalRef))
	for _, k := range slices.Sorted(maps.Keys(v.ExternalRef)) {
		refs = append(refs, oapi.BillingExternalRef{Key: k, Value: v.ExternalRef[k]})
	}
	return oapi.BillingListing{
		Id: v.ID, ProductId: v.ProductID, Channel: v.Channel, ChannelApp: nonEmpty(v.ChannelApp),
		ExternalRef: &refs, PriceSource: oapi.BillingPriceSource(v.PriceSource), AmountCents: nonZero(v.AmountCents),
		Audience: toConditions(v.Audience),
		StartsAt: v.StartsAt, EndsAt: v.EndsAt, Sort: v.Sort, Status: oapi.BillingListingStatus(v.Status),
		Version: v.Version, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
}
