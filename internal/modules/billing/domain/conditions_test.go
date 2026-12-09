package domain_test

import (
	"context"
	"testing"

	"app.local/internal/modules/billing/domain"
)

// 每处用途只允许一部分条件：上架项只能按客户端过滤（商品列表逐条判断，不能调业务规则），购买资格是会员级别和规则，
// 试用只有规则，优惠都能写。不允许的条件保存时拒绝，而不是静默忽略。
func TestConditions_AllowedFieldsPerUse(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.svc.AddEligibilityRule(domain.Definition{Name: "new_user", Title: "新用户"}, func(context.Context, domain.EligibilityQuery) (bool, error) { return true, nil })
	tier := &domain.Requirement{Group: "plan", MinTierLevel: 1}

	p := e.product(proMonthCard())
	l := &domain.Listing{ProductID: p.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		Prices: []domain.Price{{Currency: "CNY", AmountCents: 100}}, Audience: domain.Conditions{Rules: []string{"new_user"}}}
	wantCode(t, e.svc.CreateListing(ctx, l), "billing_listing_invalid")
	l.Audience = domain.Conditions{MinTier: tier}
	wantCode(t, e.svc.CreateListing(ctx, l), "billing_listing_invalid")
	l.Audience = domain.Conditions{MinVersion: "3.0", MaxVersion: "2.0"}
	wantCode(t, e.svc.CreateListing(ctx, l), "billing_listing_invalid")

	addon := addon2000()
	addon.PurchaseRequires = domain.Conditions{Platforms: []string{"web"}}
	wantCode(t, e.svc.CreateProduct(ctx, &addon), "billing_product_invalid")
	trial := domain.Trial{ProductID: p.ID, Duration: "P7D", Status: domain.TrialActive, Conditions: domain.Conditions{MinTier: tier}}
	wantCode(t, e.svc.CreateTrial(ctx, &trial), "billing_trial_invalid")
	trial.Conditions = domain.Conditions{Platforms: []string{"web"}}
	wantCode(t, e.svc.CreateTrial(ctx, &trial), "billing_trial_invalid")
	trial.Conditions = domain.Conditions{Rules: []string{"new_user"}}
	if err := e.svc.CreateTrial(ctx, &trial); err != nil {
		t.Fatalf("试用只写规则：%v", err)
	}
	promo := domain.Promotion{Name: "全都写", ProductIDs: []string{p.ID}, Status: domain.PromotionActive,
		Discount:   domain.Discount{Type: domain.DiscountPercent, Percent: 10},
		Conditions: domain.Conditions{Platforms: []string{"web"}, OS: []string{"ios"}, MinVersion: "1.0", MinTier: tier, Rules: []string{"new_user"}}}
	if err := e.svc.CreatePromotion(ctx, &promo); err != nil {
		t.Fatalf("优惠能写全部条件：%v", err)
	}
}

// 购买资格可以写业务规则（如"老用户专享"）：规则不通过时商品列表里标为不能买，下单也被拒。
func TestConditions_PurchaseRequiresRule(t *testing.T) {
	e := newEnv(t)
	loyal := map[string]bool{}
	e.svc.AddEligibilityRule(domain.Definition{Name: "loyal", Title: "老用户"}, func(_ context.Context, q domain.EligibilityQuery) (bool, error) {
		return loyal[q.UserID], nil
	})
	addon := addon2000()
	addon.PurchaseRequires = domain.Conditions{Rules: []string{"loyal"}}
	l := e.listing(e.product(addon), 2500)
	user := newUser()
	if item := e.offerFor(user, l); item.Eligible {
		t.Fatal("规则不通过时不能买")
	}
	if _, err := e.orderWith(user, l, 1, ""); err == nil {
		t.Fatal("下单也拒绝")
	}
	loyal[user] = true
	if item := e.offerFor(user, l); !item.Eligible {
		t.Fatal("规则通过后能买")
	}
}
