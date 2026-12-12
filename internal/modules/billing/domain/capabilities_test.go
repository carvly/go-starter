package domain_test

import (
	"context"
	"reflect"
	"testing"

	"app.local/internal/modules/billing/domain"
)

func same[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %+v\nwant %+v", what, got, want)
	}
}

// 「业务能力」页按级别列出卖它的商品、免费试用、兑换码批次和要求它的优惠，按资格规则列出引用它的试用和优惠；归档商品、
// 作废的批次不算。
func TestCapabilities_ReferencesByName(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.svc.AddEligibilityRule(domain.Definition{Name: "new_user", Title: "新用户"},
		func(context.Context, domain.EligibilityQuery) (bool, error) { return true, nil })
	card := e.product(proMonthCard())
	old := payCard()
	old.Status = domain.ProductArchived
	if err := e.svc.CreateProduct(ctx, &old); err != nil {
		t.Fatal(err)
	}
	promo := domain.Promotion{Name: "会员专享", ProductIDs: []string{card.ID}, Status: domain.PromotionDisabled,
		Discount:   domain.Discount{Type: domain.DiscountPercent, Percent: 10},
		Conditions: domain.Conditions{MinLevel: 1, Rules: []string{"new_user"}}}
	if err := e.svc.CreatePromotion(ctx, &promo); err != nil {
		t.Fatal(err)
	}
	trial := &domain.Trial{Enabled: false, Level: 3, Duration: "P3D", Conditions: domain.Conditions{Rules: []string{"new_user"}}}
	if err := e.svc.SaveTrial(ctx, trial); err != nil {
		t.Fatal(err)
	}
	batch, _, err := e.svc.CreateRedeemBatch(ctx, domain.RedeemBatchInput{Name: "渠道", Purpose: domain.RedeemCampaign, Level: 2, Duration: "P7D", CodeCount: 1})
	if err != nil {
		t.Fatal(err)
	}
	voided, _, err := e.svc.CreateRedeemBatch(ctx, domain.RedeemBatchInput{Name: "作废", Purpose: domain.RedeemCampaign, Level: 2, Duration: "P7D", CodeCount: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.VoidRedeemBatch(ctx, voided.ID, false, newUser(), "x"); err != nil {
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
	}
	refs := func(rs []domain.CapabilityRef) []ref {
		var out []ref
		for _, r := range rs {
			out = append(out, ref{r.Kind, r.ID, r.Relation})
		}
		return out
	}
	same(t, "级别 1", refs(c.Levels[1]), []ref{{domain.RefPromotion, promo.ID, domain.RelationMinLevel}})
	same(t, "级别 2", refs(c.Levels[2]), []ref{{domain.RefProduct, card.ID, domain.RelationSells}, {domain.RefRedeemBatch, batch.ID, domain.RelationRedeem}})
	same(t, "级别 3", refs(c.Levels[3]), []ref{{domain.RefTrial, "", domain.RelationTrial}})
	same(t, "条件", refs(c.EligibilityRules["new_user"]), []ref{
		{domain.RefTrial, "", domain.RelationTrial}, {domain.RefPromotion, promo.ID, domain.RelationCondition},
	})
	if got := c.Levels[3][0]; got.Status != "disabled" {
		t.Fatalf("试用的引用带启用状态：%+v", got)
	}
	if got := c.Levels[2][0]; got.Title != "旗舰版会员卡" || got.Status != "active" {
		t.Fatalf("引用带名称和状态：%+v", got)
	}
}

// 表单里选商品：按名称或编码搜，或者把已选的 ID 换成名称；非法 ID 直接拒绝。
func TestProductOptions(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	card := e.product(proMonthCard())
	draft := basicYearCard()
	draft.Status = domain.ProductDraft
	if err := e.svc.CreateProduct(ctx, &draft); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.ProductOptions(ctx, domain.ProductFilter{Keyword: "会员卡"}, nil)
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
