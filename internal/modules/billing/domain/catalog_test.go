package domain_test

import (
	"errors"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
)

func TestProduct_Validate(t *testing.T) {
	sub := domain.Product{Code: "pro_monthly", Kind: domain.ProductSubscription, Title: "旗舰版月付", Level: 2}
	for _, p := range []domain.Product{proMonthCard(), basicYearCard(), sub} {
		p.Status = domain.ProductDraft
		p.Normalize()
		if err := p.Validate(); err != nil {
			t.Errorf("%s: %v", p.Code, err)
		}
	}
	cases := map[string]domain.Product{
		"编码不合法":     {Code: "Bad-Code", Kind: domain.ProductMembershipCard, Title: "x", Level: 1, Duration: "P1M"},
		"类型不合法":     {Code: "c", Kind: "consumable", Title: "x", Level: 1},
		"会员卡没有时长":   {Code: "c", Kind: domain.ProductMembershipCard, Title: "x", Level: 1},
		"会员卡时长格式错":  {Code: "c", Kind: domain.ProductMembershipCard, Title: "x", Level: 1, Duration: "1 个月"},
		"会员卡时长超过上限": {Code: "c", Kind: domain.ProductMembershipCard, Title: "x", Level: 1, Duration: "P11Y"},
		"订阅写时长":     {Code: "c", Kind: domain.ProductSubscription, Title: "x", Level: 1, Duration: "P1M"},
		"没有名称":      {Code: "c", Kind: domain.ProductMembershipCard, Level: 1, Duration: "P1M"},
	}
	for name, p := range cases {
		p.Status = domain.ProductDraft
		p.Normalize()
		if err := p.Validate(); err == nil {
			t.Errorf("%s：应当校验失败", name)
		} else {
			wantCode(t, err, "billing_product_invalid")
		}
	}
}

// 草稿能改类型、级别、时长；发布后不能改（订单、订阅按它们放置），名称照样能改。
func TestUpdateProduct_ImmutableAfterPublish(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	draft := proMonthCard()
	draft.Status = domain.ProductDraft
	if err := e.svc.CreateProduct(ctx, &draft); err != nil {
		t.Fatal(err)
	}
	draft.Duration = "P3M"
	if err := e.svc.UpdateProduct(ctx, &draft); err != nil {
		t.Fatalf("草稿可以改时长：%v", err)
	}
	draft.Status = domain.ProductActive
	if err := e.svc.UpdateProduct(ctx, &draft); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*domain.Product){
		"时长": func(p *domain.Product) { p.Duration = "P1M" },
		"级别": func(p *domain.Product) { p.Level = 3 },
		"类型": func(p *domain.Product) { p.Kind, p.Duration = domain.ProductSubscription, "" },
		"编码": func(p *domain.Product) { p.Code = "other" },
	} {
		got, _ := e.svc.GetProduct(ctx, draft.ID)
		mutate(got)
		if err := e.svc.UpdateProduct(ctx, got); err != domain.ErrProductImmutable {
			t.Errorf("发布后改%s：%v", name, err)
		}
	}
	got, _ := e.svc.GetProduct(ctx, draft.ID)
	got.Title = "新名称"
	if err := e.svc.UpdateProduct(ctx, got); err != nil {
		t.Fatalf("发布后可以改名称：%v", err)
	}
	stale := *got
	stale.Version--
	wantIs(t, e.svc.UpdateProduct(ctx, &stale), domain.ErrProductConflict)
}

func TestCreateListing_ChannelRules(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	card := e.product(proMonthCard())
	sub := e.product(domain.Product{Code: "pro_monthly", Kind: domain.ProductSubscription, Title: "旗舰版月付", Level: 2})
	wantIs(t, e.svc.CreateListing(ctx, &domain.Listing{ProductID: card.ID, Channel: "nope", PriceSource: domain.PriceMerchant, Status: domain.ListingActive, AmountCents: 100}), domain.ErrUnknownChannel)
	wantIs(t, e.svc.CreateListing(ctx, &domain.Listing{ProductID: sub.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive, AmountCents: 100}), domain.ErrUnknownChannel)
	wantCode(t, e.svc.CreateListing(ctx, &domain.Listing{ProductID: card.ID, Channel: "wechatpay", PriceSource: domain.PriceChannel, Status: domain.ListingActive, ExternalRef: map[string]string{"productId": "x"}}), "billing_listing_invalid")
	wantCode(t, e.svc.CreateListing(ctx, &domain.Listing{ProductID: card.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive}), "billing_listing_invalid")
	wantCode(t, e.svc.CreateListing(ctx, &domain.Listing{ProductID: card.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive, AmountCents: -1}), "billing_listing_invalid")
	// 未启用的渠道也能配置上架项（能力和启用分开），只是不出现在商品列表里。
	l := &domain.Listing{ProductID: card.ID, Channel: "alipay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive, AmountCents: 100}
	if err := e.svc.CreateListing(ctx, l); err != nil {
		t.Fatal(err)
	}
}

func TestCatalog_FiltersAndOrder(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	pro := e.product(proMonthCard())
	maxCard := e.product(maxMonthCard())
	basic := e.product(basicYearCard())
	e.listing(pro, 5800)
	e.listing(maxCard, 9800)
	e.listing(basic, 9800)
	// 只给 Android 1.2 及以上的上架项、未启用渠道的，都不出现在 Web 的列表里。
	androidOnly := e.product(basicMonthCard())
	if err := e.svc.CreateListing(ctx, &domain.Listing{
		ProductID: androidOnly.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		Audience: domain.Conditions{Platforms: []string{"android"}, MinVersion: "1.2"}, AmountCents: 100,
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CreateListing(ctx, &domain.Listing{
		ProductID: pro.ID, Channel: "alipay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive, AmountCents: 5700,
	}); err != nil {
		t.Fatal(err)
	}

	user := newUser()
	items, err := e.svc.Catalog(ctx, user, webClient)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || items[0].Product.ID != basic.ID || items[1].Product.ID != pro.ID || items[2].Product.ID != maxCard.ID {
		t.Fatalf("按级别排序：%+v", items)
	}
	if len(items[1].Listings) != 1 || items[1].Ineligible != nil {
		t.Fatalf("未启用的支付宝不出现，没有会员时都能买：%+v", items[1])
	}

	e.buy(user, e.mustListing(pro), 1)
	items, err = e.svc.Catalog(ctx, user, webClient)
	if err != nil {
		t.Fatal(err)
	}
	if items[0].Ineligible != domain.ErrPlanChangeUnsupported || items[1].Ineligible != nil || items[2].Ineligible != nil {
		t.Errorf("买了旗舰版后专业版不能买，同级和更高的能买：%+v", items)
	}

	android, err := e.svc.Catalog(ctx, user, domain.ClientContext{Platform: "android", Version: "1.3.0+45"})
	if err != nil {
		t.Fatal(err)
	}
	if len(android) != 4 {
		t.Errorf("Android 1.3 能看到只给 Android 的上架项：%+v", android)
	}
	old, err := e.svc.Catalog(ctx, user, domain.ClientContext{Platform: "android", Version: "1.1.9"})
	if err != nil {
		t.Fatal(err)
	}
	if len(old) != 3 {
		t.Errorf("Android 1.1.9 低于最低版本：%+v", old)
	}
	none, err := e.svc.Catalog(ctx, user, domain.ClientContext{Platform: "web", OS: "macos", Channels: []string{"alipay"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Errorf("客户端只声明了未启用的支付宝：%+v", none)
	}
}

func (e *env) mustListing(p *domain.Product) *domain.Listing {
	e.t.Helper()
	ls, err := e.svc.ListingsByProduct(e.t.Context(), p.ID)
	if err != nil || len(ls) == 0 {
		e.t.Fatalf("listings of %s: %v", p.Code, err)
	}
	return ls[0]
}

func TestListing_TimeWindow(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(proMonthCard())
	start := e.clock.Add(time.Hour)
	l := &domain.Listing{
		ProductID: p.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		StartsAt: &start, AmountCents: 100,
	}
	if err := e.svc.CreateListing(ctx, l); err != nil {
		t.Fatal(err)
	}
	user := newUser()
	_, err := e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k1", Client: webClient})
	wantIs(t, err, domain.ErrListingUnavailable)
	e.advance(2 * time.Hour)
	if _, err := e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k2", Client: webClient}); err != nil {
		t.Fatalf("上架后可以下单：%v", err)
	}
}

// 发布后不能改回草稿：否则先改回草稿、再改级别或时长，就绕过了“发布后不能改”。
func TestUpdateProduct_CannotReturnToDraft(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(payCard())
	back := *p
	back.Status = domain.ProductDraft
	wantIs(t, e.svc.UpdateProduct(ctx, &back), domain.ErrProductUnpublishable)

	archived := *p
	archived.Status = domain.ProductArchived
	if err := e.svc.UpdateProduct(ctx, &archived); err != nil {
		t.Fatalf("发布后可以归档：%v", err)
	}
	again := archived
	again.Status = domain.ProductActive
	if err := e.svc.UpdateProduct(ctx, &again); err != nil {
		t.Fatalf("归档后可以重新上架：%v", err)
	}
	again.Status = domain.ProductDraft
	wantIs(t, e.svc.UpdateProduct(ctx, &again), domain.ErrProductUnpublishable)

	draft := payCard()
	draft.Code, draft.Status = "draft_card", domain.ProductDraft
	if err := e.svc.CreateProduct(ctx, &draft); err != nil {
		t.Fatal(err)
	}
	draft.Status = domain.ProductArchived
	if err := e.svc.UpdateProduct(ctx, &draft); err != nil {
		t.Fatalf("草稿可以直接归档：%v", err)
	}
}

// iOS App 内不能用我方发起的支付卖数字商品（App Store 规则）：商品列表不出现、下单被拒，与渠道无关，由 domain 统一拦截。
func TestOffer_IOSCannotUseMerchantCheckout(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(payCard()), 100)
	ios := domain.ClientContext{Platform: "ios", Channels: []string{"wechatpay"}}
	cat, err := e.svc.Catalog(ctx, newUser(), ios)
	if err != nil || len(cat) != 0 {
		t.Fatalf("iOS 的商品列表不出现：%+v %v", cat, err)
	}
	_, err = e.svc.CreateOrder(ctx, newUser(), domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k", Client: ios})
	wantIs(t, err, domain.ErrListingUnavailable)
}

// 支付环境由端、系统和网页容器推出；网页、小程序没报系统时推不出，不按某个系统猜。
func TestPaymentEnvOf(t *testing.T) {
	for _, tc := range []struct {
		client domain.ClientContext
		want   domain.PaymentEnv
		err    error
	}{
		{domain.ClientContext{Platform: "web", OS: "windows"}, domain.EnvDesktopWeb, nil},
		{domain.ClientContext{Platform: "web", OS: "ios"}, domain.EnvMobileWeb, nil},
		{domain.ClientContext{Platform: "web", OS: "harmonyos"}, domain.EnvMobileWeb, nil},
		{domain.ClientContext{Platform: "web", OS: "android", Container: "wechat"}, domain.EnvWeChatMobileWeb, nil},
		{domain.ClientContext{Platform: "web", OS: "macos", Container: "wechat"}, domain.EnvWeChatDesktopWeb, nil},
		{domain.ClientContext{Platform: "web", OS: "ios", Container: "wechat-miniprogram"}, domain.EnvMiniprogramWebView, nil},
		{domain.ClientContext{Platform: "web", Container: "wechat-miniprogram"}, domain.EnvMiniprogramWebView, nil},
		{domain.ClientContext{Platform: "web"}, "", domain.ErrClientOSRequired},
		{domain.ClientContext{Platform: "web", Container: "wechat"}, "", domain.ErrClientOSRequired},
		{domain.ClientContext{Platform: "android"}, domain.EnvAndroidApp, nil},
		{domain.ClientContext{Platform: "harmonyos"}, domain.EnvHarmonyOSApp, nil},
		{domain.ClientContext{Platform: "ios"}, domain.EnvIOSApp, nil},
		{domain.ClientContext{Platform: "wechat-miniprogram", OS: "ios"}, domain.EnvMiniprogramIOS, nil},
		{domain.ClientContext{Platform: "wechat-miniprogram", OS: "android"}, domain.EnvMiniprogramOther, nil},
		{domain.ClientContext{Platform: "wechat-miniprogram", OS: "devtools"}, domain.EnvMiniprogramOther, nil},
		{domain.ClientContext{Platform: "wechat-miniprogram"}, "", domain.ErrClientOSRequired},
		{domain.ClientContext{Platform: "alipay-miniprogram", OS: "ios"}, "", nil},
		{domain.ClientContext{}, "", nil},
	} {
		got, err := domain.PaymentEnvOf(tc.client)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("PaymentEnvOf(%+v) = %q %v, want %q %v", tc.client, got, err, tc.want, tc.err)
		}
	}
}

// 推不出支付环境时商品列表返回 client_os_required，不返回空列表（上架项不会悄悄消失）。
func TestCatalog_RequiresClientOS(t *testing.T) {
	e := newEnv(t)
	e.listing(e.product(payCard()), 100)
	for _, c := range []domain.ClientContext{{Platform: "web"}, {Platform: "wechat-miniprogram"}} {
		_, err := e.svc.Catalog(t.Context(), newUser(), c)
		wantIs(t, err, domain.ErrClientOSRequired)
	}
}

// 渠道在客户端的支付环境里没有场景（不支持这个环境或没有开通）时：商品列表不显示这个上架项，下单返回
// payment_scene_unavailable。列表和下单是同一个判断。
func TestOffer_SceneUnavailableHidesListingAndRejectsOrder(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(payCard()), 100)
	e.pay.Unavailable = []string{"mobile_web"}
	if cat, err := e.svc.Catalog(ctx, newUser(), mobileWebClient); err != nil || len(cat) != 0 {
		t.Fatalf("手机浏览器没有可用的场景，不显示：%+v %v", cat, err)
	}
	_, err := e.svc.CreateOrder(ctx, newUser(), domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k", Client: mobileWebClient})
	wantIs(t, err, domain.ErrPaymentSceneUnavailable)
	if cat, err := e.svc.Catalog(ctx, newUser(), webClient); err != nil || len(cat) != 1 {
		t.Fatalf("电脑浏览器照常显示：%+v %v", cat, err)
	}
}

// 上架项的商品和渠道不能改：订单、对账都按它们找回上架项。
func TestUpdateListing_KeepsProductAndChannel(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(payCard())
	l := e.listing(p, 100)
	other := payCard()
	other.Code = "pay_other"
	q := e.product(other)
	upd := *l
	upd.ProductID, upd.Channel, upd.AmountCents = q.ID, "alipay", 200
	if err := e.svc.UpdateListing(ctx, &upd); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.GetListing(ctx, l.ID)
	if err != nil || got.ProductID != p.ID || got.Channel != "wechatpay" || got.AmountCents != 200 {
		t.Fatalf("只改价格，商品和渠道不变：%+v %v", got, err)
	}
}

// 现在的级别更高时不能买低级别的卡：商品列表照常列出、标为不能买；下单返回 plan_change_unsupported。
func TestOffer_CannotBuyLowerTier(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	user := newUser()
	pro, max := e.listing(e.product(proMonthCard()), 5800), e.listing(e.product(maxMonthCard()), 9800)
	e.buy(user, max, 1)
	if it := e.offerFor(user, pro); it.Ineligible != domain.ErrPlanChangeUnsupported {
		t.Fatalf("旗舰版不可购买：%+v", it)
	}
	_, err := e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: pro.ID, IdempotencyKey: "k", Client: webClient})
	wantIs(t, err, domain.ErrPlanChangeUnsupported)

	// 至尊版到期后可以再买旗舰版。
	e.advance(32 * 24 * time.Hour)
	if _, err := e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: pro.ID, IdempotencyKey: "k2", Client: webClient}); err != nil {
		t.Fatalf("到期后可以买：%v", err)
	}
}
