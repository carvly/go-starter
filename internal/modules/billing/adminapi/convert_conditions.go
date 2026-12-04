package adminapi

import (
	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
)

func fromConditions(in *oapi.BillingConditions) domain.Conditions {
	if in == nil {
		return domain.Conditions{}
	}
	c := domain.Conditions{
		Platforms: value(in.Platforms), OS: value(in.Os), MinVersion: value(in.MinVersion), MaxVersion: value(in.MaxVersion),
		Rules: value(in.Rules),
	}
	if t := in.MinTier; t != nil {
		c.MinTier = &domain.Requirement{Group: t.Group, MinTierLevel: t.MinTierLevel}
	}
	return c
}

// toConditions 输出条件；空的项不输出，没写的条件是空对象。
func toConditions(c domain.Conditions) oapi.BillingConditions {
	out := oapi.BillingConditions{
		Platforms: slicePtr(c.Platforms), Os: slicePtr(c.OS), MinVersion: nonEmpty(c.MinVersion), MaxVersion: nonEmpty(c.MaxVersion),
		Rules: slicePtr(c.Rules),
	}
	if t := c.MinTier; t != nil {
		out.MinTier = &oapi.BillingRequirement{Group: t.Group, MinTierLevel: t.MinTierLevel}
	}
	return out
}
