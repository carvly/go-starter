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
	p := &domain.Product{
		Code: in.Code, Kind: domain.ProductKind(in.Kind), Title: in.Title, Description: value(in.Description),
		Period: value(in.Period), Status: domain.ProductStatus(in.Status), Grants: make([]domain.Grant, 0, len(in.Grants)),
	}
	for _, g := range in.Grants {
		p.Grants = append(p.Grants, domain.Grant{
			Type: domain.GrantType(g.Type), Group: value(g.Group), Level: value(g.Level), Key: value(g.Key),
			Duration: value(g.Duration), Amount: value(g.Amount), Kind: domain.BucketKind(value(g.Kind)),
			Per: value(g.Per), ValidFor: value(g.ValidFor), OnRefund: domain.RefundPolicy(value(g.OnRefund)),
		})
	}
	if in.PurchaseRequires != nil {
		p.PurchaseRequires = &domain.Requirement{Group: in.PurchaseRequires.Group, MinTierLevel: in.PurchaseRequires.MinTierLevel}
	}
	if in.Trial != nil {
		p.Trial = &domain.Trial{Duration: in.Trial.Duration, Rules: value(in.Trial.Rules)}
	}
	return p
}

func toGrant(g domain.Grant) oapi.BillingGrant {
	out := oapi.BillingGrant{Type: oapi.BillingGrantType(g.Type), OnRefund: (*oapi.BillingRefundPolicy)(nonEmpty(string(g.OnRefund)))}
	out.Group, out.Key, out.Duration = nonEmpty(g.Group), nonEmpty(g.Key), nonEmpty(g.Duration)
	out.Per, out.ValidFor = nonEmpty(g.Per), nonEmpty(g.ValidFor)
	out.Kind = (*oapi.BillingBucketKind)(nonEmpty(string(g.Kind)))
	if g.Level != 0 {
		out.Level = &g.Level
	}
	if g.Amount != 0 {
		out.Amount = &g.Amount
	}
	return out
}

func toProduct(v *domain.Product) oapi.BillingProduct {
	out := oapi.BillingProduct{
		Id: v.ID, Code: v.Code, Kind: oapi.BillingProductKind(v.Kind), Title: v.Title, Description: nonEmpty(v.Description),
		Period: nonEmpty(v.Period), Status: oapi.BillingProductStatus(v.Status), Version: v.Version,
		CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt, Grants: make([]oapi.BillingGrant, 0, len(v.Grants)),
	}
	for _, g := range v.Grants {
		out.Grants = append(out.Grants, toGrant(g))
	}
	if v.PurchaseRequires != nil {
		out.PurchaseRequires = &oapi.BillingRequirement{Group: v.PurchaseRequires.Group, MinTierLevel: v.PurchaseRequires.MinTierLevel}
	}
	if v.Trial != nil {
		rules := slices.Clone(v.Trial.Rules)
		out.Trial = &oapi.BillingTrial{Duration: v.Trial.Duration, Rules: &rules}
	}
	return out
}

func toProductSummary(v *domain.Product, l domain.ListingSummary) oapi.BillingProductSummary {
	p := toProduct(v)
	return oapi.BillingProductSummary{
		Id: p.Id, Code: p.Code, Kind: p.Kind, Title: p.Title, Description: p.Description, Period: p.Period, Status: p.Status,
		Version: p.Version, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, Grants: p.Grants,
		PurchaseRequires: p.PurchaseRequires, Trial: p.Trial, ListingCount: l.Total, OnSaleCount: l.OnSale,
	}
}

func fromListingInput(in oapi.BillingListingInput) *domain.Listing {
	l := &domain.Listing{
		Channel: in.Channel, ChannelApp: value(in.ChannelApp), PriceSource: domain.PriceSource(in.PriceSource),
		StartsAt: in.StartsAt, EndsAt: in.EndsAt, Sort: in.Sort, Status: domain.ListingStatus(in.Status),
		ExternalRef: map[string]string{}, Prices: make([]domain.Price, 0, len(value(in.Prices))),
		Audience: domain.Audience{
			Platforms: value(in.Audience.Platforms), OS: value(in.Audience.Os), Regions: value(in.Audience.Regions),
			MinVersion: value(in.Audience.MinVersion), MaxVersion: value(in.Audience.MaxVersion),
		},
	}
	for _, ref := range value(in.ExternalRef) {
		l.ExternalRef[ref.Key] = ref.Value
	}
	for _, p := range value(in.Prices) {
		l.Prices = append(l.Prices, domain.Price{Currency: p.Currency, AmountCents: p.AmountCents})
	}
	return l
}

func toListing(v *domain.Listing) oapi.BillingListing {
	refs := make([]oapi.BillingExternalRef, 0, len(v.ExternalRef))
	for _, k := range slices.Sorted(maps.Keys(v.ExternalRef)) {
		refs = append(refs, oapi.BillingExternalRef{Key: k, Value: v.ExternalRef[k]})
	}
	prices := make([]oapi.BillingPrice, 0, len(v.Prices))
	for _, p := range v.Prices {
		prices = append(prices, oapi.BillingPrice{Currency: p.Currency, AmountCents: p.AmountCents})
	}
	platforms, os, regions := slices.Clone(v.Audience.Platforms), slices.Clone(v.Audience.OS), slices.Clone(v.Audience.Regions)
	return oapi.BillingListing{
		Id: v.ID, ProductId: v.ProductID, Channel: v.Channel, ChannelApp: nonEmpty(v.ChannelApp),
		ExternalRef: &refs, PriceSource: oapi.BillingPriceSource(v.PriceSource), Prices: &prices,
		Audience: oapi.BillingAudience{Platforms: &platforms, Os: &os, Regions: &regions, MinVersion: nonEmpty(v.Audience.MinVersion), MaxVersion: nonEmpty(v.Audience.MaxVersion)},
		StartsAt: v.StartsAt, EndsAt: v.EndsAt, Sort: v.Sort, Status: oapi.BillingListingStatus(v.Status),
		Version: v.Version, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
}

func toMeter(v *domain.Meter) oapi.BillingMeter {
	return oapi.BillingMeter{
		Code: v.Code, Name: v.Name, Unit: v.Unit, QuotaKey: v.QuotaKey, TierGroup: nonEmpty(v.TierGroup),
		Version: v.Version, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
}

func toRate(v *domain.Rate) oapi.BillingRate {
	return oapi.BillingRate{
		Id: v.ID, MeterCode: v.MeterCode, TierLevel: v.TierLevel, Credits: v.Credits, PerUnits: v.PerUnits,
		EffectiveFrom: v.EffectiveFrom, CreatedAt: v.CreatedAt,
	}
}
