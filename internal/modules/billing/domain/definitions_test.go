package domain_test

import (
	"context"
	"errors"
	"testing"

	"app.local/internal/modules/billing/domain"
)

func wantErr(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func wantPanic(t *testing.T, name string, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Errorf("%s 应当 panic", name)
		}
	}()
	f()
}

// 后台只能从登记过的名字里选，看到的是给运营的名称：登记时必须写名称，各类按登记顺序列出，档位的级别从低到高。
func TestDefinitions_Registered(t *testing.T) {
	e := newEnv(t)
	e.withDefinitions(func(s *domain.Service) {})
	allow := func(context.Context, domain.EligibilityQuery) (bool, error) { return true, nil }
	s := e.svc
	s.AddFeature(domain.Definition{Name: "export_pdf", Title: "导出 PDF", Description: "导出对话记录"})
	s.AddQuota(domain.Definition{Name: "credits", Title: "积分"})
	s.AddTierGroup(domain.TierGroupDefinition{Definition: domain.Definition{Name: "plan", Title: "会员"},
		Levels: []domain.TierLevelDefinition{{Level: 2, Title: "专业版"}, {Level: 1, Title: "基础版"}}})
	s.AddMeter(domain.MeterDefinition{Definition: domain.Definition{Name: "chat_tokens", Title: "对话"}, Unit: "token", Quota: "credits", TierGroup: "plan"})
	s.AddEligibilityRule(domain.Definition{Name: "new_user", Title: "注册 7 天内的新用户"}, allow)
	s.AddEligibilityRule(domain.Definition{Name: "has_phone", Title: "绑定过手机号的用户"}, allow)

	got := s.Definitions()
	if len(got.Features) != 1 || got.Features[0] != (domain.Definition{Name: "export_pdf", Title: "导出 PDF", Description: "导出对话记录"}) ||
		len(got.Quotas) != 1 || len(got.Meters) != 1 || got.Meters[0].Unit != "token" ||
		len(got.EligibilityRules) != 2 || got.EligibilityRules[0].Name != "new_user" || got.EligibilityRules[1].Name != "has_phone" {
		t.Fatalf("登记过的名字 = %+v", got)
	}
	if m := got.Meters[0]; m.Quota != "credits" || m.TierGroup != "plan" {
		t.Fatalf("计量项扣的额度和定价档位组 = %+v", m)
	}
	if got.Platforms[0].Name != "android" || len(got.OS) != 3 {
		t.Fatalf("内置的端、系统：%+v %+v", got.Platforms, got.OS)
	}
	if lv := got.TierGroups[0].Levels; len(lv) != 2 || lv[0].Level != 1 || lv[1].Title != "专业版" {
		t.Fatalf("级别从低到高 = %+v", lv)
	}

	wantPanic(t, "功能没有名称", func() { s.AddFeature(domain.Definition{Name: "x"}) })
	wantPanic(t, "功能重复登记", func() { s.AddFeature(domain.Definition{Name: "export_pdf", Title: "导出"}) })
	wantPanic(t, "名字不是小写编码", func() { s.AddQuota(domain.Definition{Name: "Credits", Title: "积分"}) })
	wantPanic(t, "档位组没有级别", func() {
		s.AddTierGroup(domain.TierGroupDefinition{Definition: domain.Definition{Name: "team", Title: "团队"}})
	})
	wantPanic(t, "级别重复", func() {
		s.AddTierGroup(domain.TierGroupDefinition{Definition: domain.Definition{Name: "team", Title: "团队"},
			Levels: []domain.TierLevelDefinition{{Level: 1, Title: "a"}, {Level: 1, Title: "b"}}})
	})
	wantPanic(t, "计量项没有单位", func() {
		s.AddMeter(domain.MeterDefinition{Definition: domain.Definition{Name: "images", Title: "图片"}, Quota: "credits"})
	})
	wantPanic(t, "计量项扣的额度没登记", func() {
		s.AddMeter(domain.MeterDefinition{Definition: domain.Definition{Name: "images", Title: "图片"}, Unit: "张", Quota: "points"})
	})
	wantPanic(t, "计量项定价的档位组没登记", func() {
		s.AddMeter(domain.MeterDefinition{Definition: domain.Definition{Name: "images", Title: "图片"}, Unit: "张", Quota: "credits", TierGroup: "team"})
	})
	wantPanic(t, "资格规则重复登记", func() { s.AddEligibilityRule(domain.Definition{Name: "new_user", Title: "新用户"}, allow) })
}

// 商品、购买资格、优惠、计量项只能引用登记过的名字和级别；写错的名字不会报错，只会让权益永远判断不到，所以保存时拦下。
func TestDefinitions_ReferencesChecked(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	for name, mutate := range map[string]func(p *domain.Product){
		"功能没登记":  func(p *domain.Product) { p.Grants[1].Key = "unknown_feature" },
		"额度没登记":  func(p *domain.Product) { p.Grants[2].Key = "unknown_quota" },
		"档位组没登记": func(p *domain.Product) { p.Grants[0].Group = "unknown_group" },
		"级别没登记":  func(p *domain.Product) { p.Grants[0].Level = 9 },
		"购买资格级别错": func(p *domain.Product) {
			p.PurchaseRequires = domain.Conditions{MinTier: &domain.Requirement{Group: "plan", MinTierLevel: 9}}
		},
	} {
		p := proMonthCard()
		mutate(&p)
		if err := e.svc.CreateProduct(ctx, &p); err == nil {
			t.Errorf("%s：应当拒绝", name)
		} else {
			wantCode(t, err, "billing_product_invalid")
		}
	}

	addon := e.product(addon2000())
	tier := domain.Promotion{Name: "会员价", ProductIDs: []string{addon.ID}, Status: domain.PromotionActive,
		Discount:   domain.Discount{Type: domain.DiscountPercent, Percent: 10},
		Conditions: domain.Conditions{MinTier: &domain.Requirement{Group: "unknown_group", MinTierLevel: 1}}}
	wantCode(t, e.svc.CreatePromotion(ctx, &tier), "billing_promotion_invalid")

	wantErr(t, e.svc.CreateRate(ctx, &domain.Rate{MeterCode: "unknown_meter", Credits: 1, PerUnits: 1}), domain.ErrMeterNotFound)
	_, err := e.svc.Rates(ctx, "unknown_meter")
	wantErr(t, err, domain.ErrMeterNotFound)
	nine := 9
	wantCode(t, e.svc.CreateRate(ctx, &domain.Rate{MeterCode: "chat_tokens", TierLevel: &nine, Credits: 1, PerUnits: 1}), "billing_meter_invalid")

	l := &domain.Listing{ProductID: addon.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		Prices: []domain.Price{{Currency: "CNY", AmountCents: 100}}, Audience: domain.Conditions{Platforms: []string{"symbian"}}}
	wantCode(t, e.svc.CreateListing(ctx, l), "billing_listing_invalid")
	l.Audience = domain.Conditions{Platforms: []string{"web"}, OS: []string{"symbian"}}
	wantCode(t, e.svc.CreateListing(ctx, l), "billing_listing_invalid")
	l.Audience = domain.Conditions{Platforms: []string{"web"}, OS: []string{"ios"}}
	if err := e.svc.CreateListing(ctx, l); err != nil {
		t.Fatalf("登记过的端、系统、地区（小写地区规范化成大写）：%v", err)
	}
	region := domain.Promotion{Name: "地区价", ProductIDs: []string{addon.ID}, Status: domain.PromotionActive,
		Discount:   domain.Discount{Type: domain.DiscountPercent, Percent: 10},
		Conditions: domain.Conditions{Platforms: []string{"symbian"}}}
	wantCode(t, e.svc.CreatePromotion(ctx, &region), "billing_promotion_invalid")
}

// 业务代码查询、估价时用了没登记的名字，是开发漏了登记：直接报错，不当成"没有"静默放过。
func TestDefinitions_UnregisteredNamesFailFast(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	user := newUser()
	_, err := e.svc.Available(ctx, user, "points")
	wantErr(t, err, domain.ErrUnregistered)
	_, err = e.svc.TierLevel(ctx, user, "vip")
	wantErr(t, err, domain.ErrUnregistered)
	_, err = e.svc.Quote(ctx, user, "video_seconds", 1)
	wantErr(t, err, domain.ErrUnregistered)
	if v, err := e.svc.Available(ctx, user, "credits"); err != nil || v != 0 {
		t.Fatalf("登记过的额度照常查询：%d %v", v, err)
	}
}

// 开发后来停用了某个名字：已发布商品的权益不能改，照样能改名称和状态；草稿要重新选。
func TestDefinitions_RemovedLater(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	published := e.product(proMonthCard())
	draft := proMonthCard()
	draft.Code, draft.Status = "draft_card", domain.ProductDraft
	if err := e.svc.CreateProduct(ctx, &draft); err != nil {
		t.Fatal(err)
	}
	e.withDefinitions(func(s *domain.Service) {
		s.AddQuota(domain.Definition{Name: "credits", Title: "积分"})
		s.AddTierGroup(domain.TierGroupDefinition{Definition: domain.Definition{Name: "plan", Title: "会员"},
			Levels: []domain.TierLevelDefinition{{Level: 2, Title: "专业版"}}})
	})
	published.Title = "专业版月卡"
	if err := e.svc.UpdateProduct(ctx, published); err != nil {
		t.Fatalf("已发布商品改名称：%v", err)
	}
	draft.Title = "草稿改名"
	wantCode(t, e.svc.UpdateProduct(ctx, &draft), "billing_product_invalid")
}
