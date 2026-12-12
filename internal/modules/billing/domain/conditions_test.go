package domain_test

import (
	"context"
	"testing"

	"app.local/internal/modules/billing/domain"
)

// 每处用途只允许一部分条件：上架项只能按客户端过滤（商品列表逐条判断，不能调业务规则），试用只有规则，优惠都能写。不允许的
// 条件保存时拒绝，而不是静默忽略。
func TestConditions_AllowedFieldsPerUse(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.svc.AddEligibilityRule(domain.Definition{Name: "new_user", Title: "新用户"}, func(context.Context, domain.EligibilityQuery) (bool, error) { return true, nil })

	p := e.product(proMonthCard())
	l := &domain.Listing{ProductID: p.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		AmountCents: 100, Audience: domain.Conditions{Rules: []string{"new_user"}}}
	wantCode(t, e.svc.CreateListing(ctx, l), "billing_listing_invalid")
	l.Audience = domain.Conditions{MinLevel: 1}
	wantCode(t, e.svc.CreateListing(ctx, l), "billing_listing_invalid")
	l.Audience = domain.Conditions{MinVersion: "3.0", MaxVersion: "2.0"}
	wantCode(t, e.svc.CreateListing(ctx, l), "billing_listing_invalid")

	trial := domain.Trial{Enabled: true, Level: 1, Duration: "P7D", Conditions: domain.Conditions{MinLevel: 1}}
	wantCode(t, e.svc.SaveTrial(ctx, &trial), "billing_trial_invalid")
	trial.Conditions = domain.Conditions{Platforms: []string{"web"}}
	wantCode(t, e.svc.SaveTrial(ctx, &trial), "billing_trial_invalid")
	trial.Conditions = domain.Conditions{Rules: []string{"new_user"}}
	if err := e.svc.SaveTrial(ctx, &trial); err != nil {
		t.Fatalf("试用只写规则：%v", err)
	}
	promo := domain.Promotion{Name: "全都写", ProductIDs: []string{p.ID}, Status: domain.PromotionActive,
		Discount:   domain.Discount{Type: domain.DiscountPercent, Percent: 10},
		Conditions: domain.Conditions{Platforms: []string{"web"}, OS: []string{"ios"}, MinVersion: "1.0", MinLevel: 1, Rules: []string{"new_user"}}}
	if err := e.svc.CreatePromotion(ctx, &promo); err != nil {
		t.Fatalf("优惠能写全部条件：%v", err)
	}
	promo.Conditions = domain.Conditions{MinLevel: 4}
	wantCode(t, e.svc.UpdatePromotion(ctx, &promo), "billing_promotion_invalid")
}
