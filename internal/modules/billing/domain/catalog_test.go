package domain_test

import (
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
)

func TestProduct_Validate(t *testing.T) {
	valid := []domain.Product{proMonthCard(), basicYearCard(), addon2000(), topup100(), templatesPack()}
	for _, p := range valid {
		p.Status = domain.ProductDraft
		p.Normalize()
		if err := p.Validate(); err != nil {
			t.Errorf("%s: %v", p.Code, err)
		}
	}
	tier := domain.Grant{Type: domain.GrantTier, Group: "plan", Level: 1}
	cases := map[string]domain.Product{
		"编码不合法":          {Code: "Bad-Code", Kind: domain.ProductConsumable, Title: "x", Grants: addon2000().Grants},
		"月卡没有周期":         {Code: "c", Kind: domain.ProductNonRenewing, Title: "x", Grants: []domain.Grant{tier}},
		"消耗型有周期":         {Code: "c", Kind: domain.ProductConsumable, Title: "x", Period: "P1M", Grants: addon2000().Grants},
		"没有权益":           {Code: "c", Kind: domain.ProductConsumable, Title: "x"},
		"月卡没有档位":         {Code: "c", Kind: domain.ProductNonRenewing, Title: "x", Period: "P1M", Grants: []domain.Grant{{Type: domain.GrantFeature, Key: "f"}}},
		"月卡两个档位":         {Code: "c", Kind: domain.ProductNonRenewing, Title: "x", Period: "P1M", Grants: []domain.Grant{tier, tier}},
		"加油包给档位":         {Code: "c", Kind: domain.ProductConsumable, Title: "x", Grants: []domain.Grant{tier}},
		"月卡带一次性额度":       {Code: "c", Kind: domain.ProductNonRenewing, Title: "x", Period: "P1M", Grants: []domain.Grant{tier, {Type: domain.GrantQuota, Key: "credits", Amount: 1}}},
		"加油包按周期发":        {Code: "c", Kind: domain.ProductConsumable, Title: "x", Grants: []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 1, Per: "P1M"}}},
		"额度周期长于计费周期":     {Code: "c", Kind: domain.ProductNonRenewing, Title: "x", Period: "P1M", Grants: []domain.Grant{tier, {Type: domain.GrantQuota, Key: "credits", Amount: 1, Per: "P1Y"}}},
		"计费周期不是额度周期的整数倍": {Code: "c", Kind: domain.ProductNonRenewing, Title: "x", Period: "P1M", Grants: []domain.Grant{tier, {Type: domain.GrantQuota, Key: "credits", Amount: 1, Per: "P7D"}}},
		"充值有有效期":         {Code: "c", Kind: domain.ProductConsumable, Title: "x", Grants: []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 1, Kind: domain.BucketTopup, ValidFor: "P30D"}}},
		"充值改退款策略":        {Code: "c", Kind: domain.ProductConsumable, Title: "x", Grants: []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 1, Kind: domain.BucketTopup, OnRefund: domain.RefundKeep}}},
		"额度为 0":          {Code: "c", Kind: domain.ProductConsumable, Title: "x", Grants: []domain.Grant{{Type: domain.GrantQuota, Key: "credits"}}},
		"月卡功能写时长":        {Code: "c", Kind: domain.ProductNonRenewing, Title: "x", Period: "P1M", Grants: []domain.Grant{tier, {Type: domain.GrantFeature, Key: "f", Duration: "P7D"}}},
		"买断功能写时长":        {Code: "c", Kind: domain.ProductNonConsumable, Title: "x", Grants: []domain.Grant{{Type: domain.GrantFeature, Key: "f", Duration: "P7D"}}},
		"同一功能写两次":        {Code: "c", Kind: domain.ProductNonConsumable, Title: "x", Grants: []domain.Grant{{Type: domain.GrantFeature, Key: "f"}, {Type: domain.GrantFeature, Key: "f"}}},
		"购买资格不完整":        {Code: "c", Kind: domain.ProductConsumable, Title: "x", Grants: addon2000().Grants, PurchaseRequires: domain.Conditions{MinTier: &domain.Requirement{Group: "plan"}}},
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

func TestProduct_NormalizeDefaults(t *testing.T) {
	p := proMonthCard()
	p.Normalize()
	if p.Grants[0].OnRefund != domain.RefundRevoke || p.Grants[2].Kind != domain.BucketPeriod || p.Grants[2].OnRefund != domain.RefundRevokeRemaining {
		t.Errorf("默认值 = %+v", p.Grants)
	}
	topup := topup100()
	topup.Normalize()
	if topup.Grants[0].OnRefund != domain.RefundRevokeRefunded {
		t.Errorf("充值的退款策略 = %s", topup.Grants[0].OnRefund)
	}
}

func TestUpdateProduct_GrantsImmutableAfterPublish(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	draft := addon2000()
	draft.Status = domain.ProductDraft
	if err := e.svc.CreateProduct(ctx, &draft); err != nil {
		t.Fatal(err)
	}
	draft.Grants[0].Amount = 3000
	if err := e.svc.UpdateProduct(ctx, &draft); err != nil {
		t.Fatalf("草稿可以改权益声明：%v", err)
	}
	draft.Status = domain.ProductActive
	if err := e.svc.UpdateProduct(ctx, &draft); err != nil {
		t.Fatal(err)
	}
	draft.Grants[0].Amount = 4000
	wantIs(t, e.svc.UpdateProduct(ctx, &draft), domain.ErrProductImmutable)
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
	addon := e.product(addon2000())
	sub := e.product(domain.Product{
		Code: "plan_pro_monthly", Kind: domain.ProductSubscription, Title: "Pro 月付", Period: "P1M",
		Grants: []domain.Grant{{Type: domain.GrantTier, Group: "plan", Level: 2}},
	})
	price := []domain.Price{{Currency: "cny", AmountCents: 100}}
	wantIs(t, e.svc.CreateListing(ctx, &domain.Listing{ProductID: addon.ID, Channel: "nope", PriceSource: domain.PriceMerchant, Status: domain.ListingActive, Prices: price}), domain.ErrUnknownChannel)
	wantIs(t, e.svc.CreateListing(ctx, &domain.Listing{ProductID: sub.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive, Prices: price}), domain.ErrUnknownChannel)
	wantCode(t, e.svc.CreateListing(ctx, &domain.Listing{ProductID: addon.ID, Channel: "wechatpay", PriceSource: domain.PriceChannel, Status: domain.ListingActive, ExternalRef: map[string]string{"productId": "x"}}), "billing_listing_invalid")
	wantCode(t, e.svc.CreateListing(ctx, &domain.Listing{ProductID: addon.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive}), "billing_listing_invalid")
	// 未启用的渠道也能配置上架项（能力和启用分开），只是不出现在商品列表里。
	l := &domain.Listing{ProductID: addon.ID, Channel: "alipay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive, Prices: price}
	if err := e.svc.CreateListing(ctx, l); err != nil {
		t.Fatal(err)
	}
	if l.Prices[0].Currency != "CNY" {
		t.Errorf("币种应当规范成大写：%s", l.Prices[0].Currency)
	}
}

func TestCatalog_FiltersAndRelations(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	pro := e.product(proMonthCard())
	maxCard := e.product(maxMonthCard())
	addon := e.product(addon2000())
	e.listing(pro, 5800)
	e.listing(maxCard, 9800)
	e.listing(addon, 2500)
	// 只给 iOS 1.2 及以上的上架项、已下架的、未启用渠道的，都不出现在 Web 的列表里。
	iosOnly := e.product(templatesPack())
	if err := e.svc.CreateListing(ctx, &domain.Listing{
		ProductID: iosOnly.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		Audience: domain.Conditions{Platforms: []string{"android"}, MinVersion: "1.2"}, Prices: []domain.Price{{Currency: "CNY", AmountCents: 100}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CreateListing(ctx, &domain.Listing{
		ProductID: addon.ID, Channel: "alipay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive, Prices: []domain.Price{{Currency: "CNY", AmountCents: 2400}},
	}); err != nil {
		t.Fatal(err)
	}

	user := newUser()
	c, err := e.svc.Catalog(ctx, user, webClient)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Groups) != 1 || c.Groups[0].Group != "plan" || len(c.Groups[0].Tiers) != 2 {
		t.Fatalf("groups = %+v", c.Groups)
	}
	if c.Groups[0].Tiers[0].Product.Code != "plan_pro_card" || c.Groups[0].Tiers[0].Relation != domain.RelationNew {
		t.Errorf("组内按级别排序、未购买时 relation=new：%+v", c.Groups[0].Tiers[0])
	}
	if len(c.Addons) != 1 || c.Addons[0].Eligible || len(c.Addons[0].Listings) != 1 {
		t.Fatalf("加油包要求订阅用户才能买，未启用的支付宝不出现：%+v", c.Addons)
	}

	e.buy(user, e.mustListing(pro), 1)
	c, err = e.svc.Catalog(ctx, user, webClient)
	if err != nil {
		t.Fatal(err)
	}
	if c.Groups[0].CurrentLevel != 2 || c.Groups[0].Tiers[0].Relation != domain.RelationCurrent || c.Groups[0].Tiers[1].Relation != domain.RelationUpgrade {
		t.Errorf("购买后的 relation：%+v", c.Groups[0])
	}
	if !c.Addons[0].Eligible || len(c.Quota) != 1 || c.Quota[0].Total != 5000 {
		t.Errorf("购买后加油包可买、带上余额：%+v %+v", c.Addons, c.Quota)
	}

	android, err := e.svc.Catalog(ctx, user, domain.ClientContext{Platform: "android", Version: "1.3.0+45"})
	if err != nil {
		t.Fatal(err)
	}
	if len(android.Addons) != 2 {
		t.Errorf("Android 1.3 能看到只给 Android 的上架项：%+v", android.Addons)
	}
	old, err := e.svc.Catalog(ctx, user, domain.ClientContext{Platform: "android", Version: "1.1.9"})
	if err != nil {
		t.Fatal(err)
	}
	if len(old.Addons) != 1 {
		t.Errorf("Android 1.1.9 低于最低版本：%+v", old.Addons)
	}
	none, err := e.svc.Catalog(ctx, user, domain.ClientContext{Platform: "web", Channels: []string{"alipay"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(none.Groups)+len(none.Addons) != 0 {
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
	addon := e.product(templatesPack())
	start := e.clock.Add(time.Hour)
	l := &domain.Listing{
		ProductID: addon.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		StartsAt: &start, Prices: []domain.Price{{Currency: "CNY", AmountCents: 100}},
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

// 商品列表和下单用同一份判断：买断商品买过之后，列表里标成不能买，下单返回 already_owned。
func TestCatalog_OwnedNonConsumableIsIneligible(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(templatesPack()), 1200)
	user := newUser()
	c, err := e.svc.Catalog(ctx, user, webClient)
	if err != nil || len(c.Addons) != 1 || !c.Addons[0].Eligible {
		t.Fatalf("没买过时可以买：%+v %v", c, err)
	}
	e.buy(user, l, 1)
	c, err = e.svc.Catalog(ctx, user, webClient)
	if err != nil || len(c.Addons) != 1 || c.Addons[0].Eligible {
		t.Fatalf("买过之后列表里标成不能买：%+v %v", c, err)
	}
	_, err = e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "again", Client: webClient})
	wantIs(t, err, domain.ErrAlreadyOwned)
}

// 发布后不能改回草稿：否则先改回草稿、再改 grants，就绕过了"发布后权益声明不能改"，已卖出的订单会按改过的 grants 收回。
func TestUpdateProduct_CannotReturnToDraft(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(topup100())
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

	draft := topup100()
	draft.Code, draft.Status = "draft_topup", domain.ProductDraft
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
	l := e.listing(e.product(topup100()), 100)
	ios := domain.ClientContext{Platform: "ios", Channels: []string{"wechatpay"}}
	cat, err := e.svc.Catalog(ctx, newUser(), ios)
	if err != nil || len(cat.Addons) != 0 {
		t.Fatalf("iOS 的商品列表不出现：%+v %v", cat.Addons, err)
	}
	_, err = e.svc.CreateOrder(ctx, newUser(), domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: "k", Client: ios})
	wantIs(t, err, domain.ErrListingUnavailable)
}

// 上架项的商品和渠道不能改：订单、对账都按它们找回上架项。
func TestUpdateListing_KeepsProductAndChannel(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(topup100())
	l := e.listing(p, 100)
	other := topup100()
	other.Code = "topup_other"
	q := e.product(other)
	upd := *l
	upd.ProductID, upd.Channel, upd.Prices = q.ID, "alipay", []domain.Price{{Currency: "cny", AmountCents: 200}}
	if err := e.svc.UpdateListing(ctx, &upd); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.GetListing(ctx, l.ID)
	if err != nil || got.ProductID != p.ID || got.Channel != "wechatpay" || got.Prices[0].AmountCents != 200 || got.Prices[0].Currency != "CNY" {
		t.Fatalf("只改价格，商品和渠道不变：%+v %v", got, err)
	}
}

// 当前有效档位更高时不能买低档位的卡（月卡不支持降级，当前的卡到期后再买）：Max 有效期内买 Pro，Pro 那段会被 Max 盖住，
// 等于白买。商品列表照常列出，标为 downgrade、不可购买；下单返回 plan_change_unsupported。
func TestOffer_CannotBuyLowerTier(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	user := newUser()
	pro, max := e.listing(e.product(proMonthCard()), 5800), e.listing(e.product(maxMonthCard()), 9800)
	e.buy(user, max, 1)
	cat, err := e.svc.Catalog(ctx, user, webClient)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range cat.Groups[0].Tiers {
		if it.Product.ID == pro.ProductID && (it.Relation != domain.RelationDowngrade || it.Eligible) {
			t.Fatalf("Pro 标为 downgrade、不可购买：%+v", it)
		}
	}
	_, err = e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: pro.ID, IdempotencyKey: "k", Client: webClient})
	wantIs(t, err, domain.ErrPlanChangeUnsupported)

	// Max 到期后可以再买 Pro。
	e.advance(32 * 24 * time.Hour)
	if _, err := e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: pro.ID, IdempotencyKey: "k2", Client: webClient}); err != nil {
		t.Fatalf("到期后可以买：%v", err)
	}
}

// 上架项的币种按渠道校验：渠道只收它声明的币种（微信支付只收人民币），建上架项时就拒绝，而不是拖到预下单才失败。
func TestCreateListing_CurrencyMustBeSupportedByChannel(t *testing.T) {
	e := newEnv(t)
	p := e.product(topup100())
	l := &domain.Listing{ProductID: p.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		Prices: []domain.Price{{Currency: "CNY", AmountCents: 100}, {Currency: "jpy", AmountCents: 20}}}
	wantCode(t, e.svc.CreateListing(t.Context(), l), "billing_listing_invalid")
}
