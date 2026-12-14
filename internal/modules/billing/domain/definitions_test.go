package domain_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"app.local/internal/kit/clientenv"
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

// 级别和资格规则由业务登记：级别 1 到 3 个、从 1 连续、每级有名称，只能登记一次；规则必须写名称，按登记顺序列出。
func TestDefinitions_Registered(t *testing.T) {
	e := newEnv(t)
	e.withDefinitions(func(s *domain.Service) {})
	allow := func(context.Context, domain.EligibilityQuery) (bool, error) { return true, nil }
	s := e.svc
	wantPanic(t, "没有级别", func() { s.SetLevels() })
	wantPanic(t, "多于 3 个", func() {
		s.SetLevels(domain.Level{Level: 1, Title: "a"}, domain.Level{Level: 2, Title: "b"}, domain.Level{Level: 3, Title: "c"}, domain.Level{Level: 4, Title: "d"})
	})
	wantPanic(t, "不从 1 开始", func() { s.SetLevels(domain.Level{Level: 2, Title: "b"}) })
	wantPanic(t, "不连续", func() { s.SetLevels(domain.Level{Level: 1, Title: "a"}, domain.Level{Level: 3, Title: "c"}) })
	wantPanic(t, "缺名称", func() { s.SetLevels(domain.Level{Level: 1}) })
	s.SetLevels(domain.Level{Level: 1, Title: "专业版"}, domain.Level{Level: 2, Title: "旗舰版"})
	wantPanic(t, "登记两次", func() { s.SetLevels(domain.Level{Level: 1, Title: "专业版"}) })
	s.AddEligibilityRule(domain.Definition{Name: "new_user", Title: "注册 7 天内的新用户"}, allow)
	s.AddEligibilityRule(domain.Definition{Name: "has_phone", Title: "绑定过手机号的用户"}, allow)

	got := s.Definitions()
	if len(got.Levels) != 2 || got.Levels[1].Title != "旗舰版" ||
		len(got.EligibilityRules) != 2 || got.EligibilityRules[0].Name != "new_user" || got.EligibilityRules[1].Name != "has_phone" {
		t.Fatalf("登记过的名字 = %+v", got)
	}
	var oses []string
	for _, d := range got.OS {
		oses = append(oses, d.Name)
	}
	if got.Platforms[0].Name != "android" || !slices.Equal(oses, clientenv.OSes) {
		t.Fatalf("内置的端、系统（系统就是 clientenv 的统一词表）：%+v %v", got.Platforms, oses)
	}
	if s.LevelTitle(0) != "" || s.LevelTitle(2) != "旗舰版" || s.LevelTitle(3) != "旗舰版" {
		t.Fatal("级别名称：超过最高登记级别的按最高级别显示")
	}
	wantPanic(t, "规则没有名称", func() { s.AddEligibilityRule(domain.Definition{Name: "x"}, allow) })
	wantPanic(t, "名字不是小写编码", func() { s.AddEligibilityRule(domain.Definition{Name: "NewUser", Title: "新用户"}, allow) })
	wantPanic(t, "资格规则重复登记", func() { s.AddEligibilityRule(domain.Definition{Name: "new_user", Title: "新用户"}, allow) })
}

// 商品、优惠、上架项只能引用登记过的级别、端和系统：写错的会让判断永远不成立，所以保存时拦下。
func TestDefinitions_ReferencesChecked(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	for name, level := range map[string]int{"级别没登记": 4, "级别为 0": 0} {
		p := proMonthCard()
		p.Level = level
		if err := e.svc.CreateProduct(ctx, &p); err == nil {
			t.Errorf("%s：应当拒绝", name)
		} else {
			wantCode(t, err, "billing_product_invalid")
		}
	}

	card := e.product(proMonthCard())
	tier := domain.Promotion{Name: "会员价", ProductIDs: []string{card.ID}, Status: domain.PromotionActive,
		Discount:   domain.Discount{Type: domain.DiscountPercent, Percent: 10},
		Conditions: domain.Conditions{MinLevel: 4}}
	wantCode(t, e.svc.CreatePromotion(ctx, &tier), "billing_promotion_invalid")

	l := &domain.Listing{ProductID: card.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		AmountCents: 100, Audience: domain.Conditions{Platforms: []string{"symbian"}}}
	wantCode(t, e.svc.CreateListing(ctx, l), "billing_listing_invalid")
	l.Audience = domain.Conditions{Platforms: []string{"web"}, OS: []string{"symbian"}}
	wantCode(t, e.svc.CreateListing(ctx, l), "billing_listing_invalid")
	l.Audience = domain.Conditions{Platforms: []string{"web"}, OS: []string{"ios"}}
	if err := e.svc.CreateListing(ctx, l); err != nil {
		t.Fatalf("登记过的端、系统：%v", err)
	}
	region := domain.Promotion{Name: "地区价", ProductIDs: []string{card.ID}, Status: domain.PromotionActive,
		Discount:   domain.Discount{Type: domain.DiscountPercent, Percent: 10},
		Conditions: domain.Conditions{Platforms: []string{"symbian"}}}
	wantCode(t, e.svc.CreatePromotion(ctx, &region), "billing_promotion_invalid")
}

// 业务减少级别（三级减为两级）：已有的高级别时长、商品按最高登记级别对待（读、放置都按它），不改数据；已发布的商品照样能改
// 名称，草稿要重新选级别。
func TestDefinitions_LevelsReducedLater(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	user := newUser()
	maxCard := e.product(maxMonthCard())
	e.buy(user, e.listing(maxCard, 9800), 1)
	draft := maxMonthCard()
	draft.Code, draft.Status = "draft_card", domain.ProductDraft
	if err := e.svc.CreateProduct(ctx, &draft); err != nil {
		t.Fatal(err)
	}
	e.withDefinitions(func(s *domain.Service) {
		s.SetLevels(domain.Level{Level: 1, Title: "专业版"}, domain.Level{Level: 2, Title: "旗舰版"})
	})
	if lvl := e.level(user); lvl != 2 {
		t.Fatalf("三级的时长按最高登记级别读：%d", lvl)
	}
	maxCard.Title = "旗舰版 Plus"
	if err := e.svc.UpdateProduct(ctx, maxCard); err != nil {
		t.Fatalf("已发布商品改名称：%v", err)
	}
	draft.Title = "草稿改名"
	wantCode(t, e.svc.UpdateProduct(ctx, &draft), "billing_product_invalid")
	// 同级（按最高登记级别）的卡照常接在后面。
	e.buy(user, e.listing(e.product(proMonthCard()), 5800), 1)
	if until := e.planUntil(user); !until.Equal(date(3, 15)) {
		t.Fatalf("按同级排队：%s", until)
	}
}
