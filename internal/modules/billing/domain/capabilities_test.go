package domain_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
)

func same[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %+v\nwant %+v", what, got, want)
	}
}

// 「业务能力」页按名字列出引用它的商品、优惠、免费试用和计量项，运营据此看懂一个额度从哪里来、被什么用掉；归档商品不算，
// 但试用的内容商品归档了仍按试用列出（归档只停止售卖）。
func TestCapabilities_ReferencesByName(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.svc.AddEligibilityRule(domain.Definition{Name: "new_user", Title: "新用户"},
		func(context.Context, domain.EligibilityQuery) (bool, error) { return true, nil })
	card := e.product(proMonthCard())
	addon := e.product(addon2000())
	old := topup100()
	old.Status = domain.ProductArchived
	if err := e.svc.CreateProduct(ctx, &old); err != nil {
		t.Fatal(err)
	}
	promo := domain.Promotion{Name: "会员加油包", ProductIDs: []string{addon.ID}, Status: domain.PromotionDisabled,
		Discount:   domain.Discount{Type: domain.DiscountPercent, Percent: 10},
		Conditions: domain.Conditions{MinTier: &domain.Requirement{Group: "plan", MinTierLevel: 2}, Rules: []string{"new_user"}}}
	if err := e.svc.CreatePromotion(ctx, &promo); err != nil {
		t.Fatal(err)
	}
	maxCard := maxMonthCard()
	maxCard.Status = domain.ProductArchived
	if err := e.svc.CreateProduct(ctx, &maxCard); err != nil {
		t.Fatal(err)
	}
	trial := &domain.Trial{ProductID: maxCard.ID, Duration: "P3D", Status: domain.TrialInactive, Conditions: domain.Conditions{Rules: []string{"new_user"}}}
	if err := e.svc.CreateTrial(ctx, trial); err != nil {
		t.Fatal(err)
	}

	c, err := e.svc.Capabilities(ctx)
	if err != nil {
		t.Fatal(err)
	}
	type ref struct {
		kind     domain.CapabilityRefKind
		id       string
		relation domain.CapabilityRelation
		level    int
	}
	refs := func(rs []domain.CapabilityRef) []ref {
		var out []ref
		for _, r := range rs {
			out = append(out, ref{r.Kind, r.ID, r.Relation, r.Level})
		}
		return out
	}
	same(t, "功能", refs(c.Features["export_pdf"]), []ref{{domain.RefProduct, card.ID, domain.RelationGrant, 0}})
	same(t, "额度 credits", refs(c.Quotas["credits"]), []ref{
		{domain.RefProduct, card.ID, domain.RelationGrant, 0}, {domain.RefProduct, addon.ID, domain.RelationGrant, 0},
		{domain.RefMeter, "chat_tokens", domain.RelationDeducts, 0}, {domain.RefMeter, "images", domain.RelationDeducts, 0},
	})
	same(t, "档位组", refs(c.TierGroups["plan"]), []ref{
		{domain.RefProduct, card.ID, domain.RelationGrant, 2}, {domain.RefProduct, addon.ID, domain.RelationPurchaseRequires, 1},
		{domain.RefTrial, trial.ID, domain.RelationTrial, 3}, {domain.RefPromotion, promo.ID, domain.RelationMinTier, 2},
		{domain.RefMeter, "chat_tokens", domain.RelationTierPricing, 0},
	})
	same(t, "条件", refs(c.EligibilityRules["new_user"]), []ref{
		{domain.RefTrial, trial.ID, domain.RelationTrial, 0}, {domain.RefPromotion, promo.ID, domain.RelationCondition, 0},
	})
	if got := c.EligibilityRules["new_user"][0]; got.Title != "Max 月卡" || got.Status != "inactive" {
		t.Fatalf("试用的引用带内容商品名称和试用状态：%+v", got)
	}
	if got := c.Quotas["credits"][0]; got.Title != "Pro 月卡" || got.Status != "active" {
		t.Fatalf("引用带名称和状态：%+v", got)
	}
}

// 表单里选商品：按名称或编码搜，或者把已选的 ID 换成名称；非法 ID 直接拒绝。
func TestProductOptions(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	card := e.product(proMonthCard())
	draft := addon2000()
	draft.Status = domain.ProductDraft
	if err := e.svc.CreateProduct(ctx, &draft); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.ProductOptions(ctx, domain.ProductFilter{Keyword: "月卡"}, nil)
	if err != nil || len(got) != 1 || got[0].ID != card.ID {
		t.Fatalf("按名称搜：%v %v", got, err)
	}
	got, err = e.svc.ProductOptions(ctx, domain.ProductFilter{Status: []domain.ProductStatus{domain.ProductActive}}, []string{card.ID, draft.ID})
	if err != nil || len(got) != 1 || got[0].ID != card.ID {
		t.Fatalf("按 ID 取、只要已发布的：%v %v", got, err)
	}
	_, err = e.svc.ProductOptions(ctx, domain.ProductFilter{}, []string{"not-a-uuid"})
	wantErr(t, err, domain.ErrProductIDsInvalid)
}

// 计量项列表：开发登记的全部计量项，各带现在生效的通用价格和各级别的专属价格，以后才生效的不算。
func TestListMeters_CurrentRates(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	two := 2
	for _, r := range []*domain.Rate{
		{MeterCode: "chat_tokens", Credits: 3, PerUnits: 1000, EffectiveFrom: e.clock.Add(-2 * time.Hour)},
		{MeterCode: "chat_tokens", Credits: 4, PerUnits: 1000, EffectiveFrom: e.clock.Add(-time.Hour)},
		{MeterCode: "chat_tokens", Credits: 5, PerUnits: 1000, EffectiveFrom: e.clock.Add(time.Hour)},
		{MeterCode: "chat_tokens", TierLevel: &two, Credits: 2, PerUnits: 1000, EffectiveFrom: e.clock.Add(-time.Hour)},
	} {
		if err := e.svc.CreateRate(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	ms, err := e.svc.ListMeters(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 || ms[0].Name != "chat_tokens" || ms[1].Name != "images" || len(ms[1].CurrentRates) != 0 {
		t.Fatalf("按登记顺序列出全部计量项：%+v", ms)
	}
	cur := ms[0].CurrentRates
	if len(cur) != 2 || cur[0].TierLevel != nil || cur[0].Credits != 4 || *cur[1].TierLevel != 2 || cur[1].Credits != 2 {
		t.Fatalf("现在生效的价格：%+v", cur)
	}
}
