package domaintest

import (
	"slices"

	"app.local/internal/modules/billing/domain"
)

// Define 登记测试数据里用到的功能、额度、档位组和计量项：后台配置只能引用登记过的名字。已经登记过的名字（如组合根的
// 业务能力清单登记的 plan、credits）跳过，沿用已有的登记。
func Define(s *domain.Service) {
	have := s.Definitions()
	named := func(ds []domain.Definition, name string) bool {
		return slices.ContainsFunc(ds, func(d domain.Definition) bool { return d.Name == name })
	}
	for _, name := range []string{"export_pdf", "premium", "premium_templates", "templates", "f"} {
		if !named(have.Features, name) {
			s.AddFeature(domain.Definition{Name: name, Title: "功能 " + name})
		}
	}
	for _, name := range []string{"credits", "images", "bonus_credits", "k", "k0", "k1", "k2", "up", "card", "again"} {
		if !named(have.Quotas, name) {
			s.AddQuota(domain.Definition{Name: name, Title: "额度 " + name})
		}
	}
	levels := []domain.TierLevelDefinition{{Level: 1, Title: "基础版"}, {Level: 2, Title: "专业版"}, {Level: 3, Title: "旗舰版"}, {Level: 4, Title: "企业版"}}
	for _, name := range []string{"plan", "team", "group", "addon_plan"} {
		if !slices.ContainsFunc(have.TierGroups, func(g domain.TierGroupDefinition) bool { return g.Name == name }) {
			s.AddTierGroup(domain.TierGroupDefinition{Definition: domain.Definition{Name: name, Title: "档位组 " + name}, Levels: levels})
		}
	}
	for _, m := range []domain.MeterDefinition{
		{Definition: domain.Definition{Name: "chat_tokens", Title: "对话"}, Unit: "token", Quota: "credits", TierGroup: "plan"},
		{Definition: domain.Definition{Name: "images", Title: "图片"}, Unit: "张", Quota: "credits"},
	} {
		if !slices.ContainsFunc(have.Meters, func(x domain.MeterDefinition) bool { return x.Name == m.Name }) {
			s.AddMeter(m)
		}
	}
}
