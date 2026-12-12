package adminapi

import (
	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
)

func fromConditions(in *oapi.BillingConditions) domain.Conditions {
	if in == nil {
		return domain.Conditions{}
	}
	return domain.Conditions{
		Platforms: value(in.Platforms), OS: value(in.Os), MinVersion: value(in.MinVersion), MaxVersion: value(in.MaxVersion),
		MinLevel: value(in.MinLevel), Rules: value(in.Rules),
	}
}

// toConditions 输出条件；空的项不输出，没写的条件是空对象。
func toConditions(c domain.Conditions) oapi.BillingConditions {
	return oapi.BillingConditions{
		Platforms: slicePtr(c.Platforms), Os: slicePtr(c.OS), MinVersion: nonEmpty(c.MinVersion), MaxVersion: nonEmpty(c.MaxVersion),
		MinLevel: nonZero(c.MinLevel), Rules: slicePtr(c.Rules),
	}
}
