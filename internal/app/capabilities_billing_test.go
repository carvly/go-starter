package app

import "testing"

// 搭好就能用：业务能力清单预置了会员和积分，后台建商品时有东西可选，不用先改代码。
func TestBillingCapabilities_DefaultCatalog(t *testing.T) {
	d := buildModules(newZeroInfra(), testModuleConfigs(t)).Billing.Service.Definitions()
	if len(d.TierGroups) != 1 || d.TierGroups[0].Name != "plan" || len(d.TierGroups[0].Levels) != 2 {
		t.Fatalf("预置会员（基础版、专业版）：%+v", d.TierGroups)
	}
	if len(d.Quotas) != 1 || d.Quotas[0].Name != "credits" || d.Quotas[0].Title != "积分" {
		t.Fatalf("预置积分：%+v", d.Quotas)
	}
}
