package domain_test

import (
	"context"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
)

func (e *env) promotion(p domain.Promotion) *domain.Promotion {
	e.t.Helper()
	if p.Status == "" {
		p.Status = domain.PromotionActive
	}
	if err := e.svc.CreatePromotion(e.t.Context(), &p); err != nil {
		e.t.Fatalf("CreatePromotion: %v", err)
	}
	return &p
}

func (e *env) orderWith(user string, l *domain.Listing, qty int64, code string) (*domain.Order, error) {
	return e.svc.CreateOrder(e.t.Context(), user, domain.CreateOrderInput{
		ListingID: l.ID, Quantity: qty, IdempotencyKey: newUser(), Client: webClient, PromotionCode: code,
	})
}

func (e *env) payOrder(o *domain.Order) {
	e.t.Helper()
	if err := e.svc.ConfirmPayment(e.t.Context(), "wechatpay", o.ID, e.paidBy(o, "txn-"+o.ID)); err != nil {
		e.t.Fatalf("ConfirmPayment: %v", err)
	}
}

// 自动适用的优惠：商品列表给出优惠后的单价，下单按它算（每件减的 × 件数），每人一次的用过后恢复原价。
func TestPromotion_AutoAppliesOncePerUser(t *testing.T) {
	e := newEnv(t)
	addon := addon2000()
	addon.PurchaseRequires = nil
	p := e.product(addon)
	l := e.listing(p, 2500)
	promo := e.promotion(domain.Promotion{
		Name: "首单八折", ProductIDs: []string{p.ID}, OncePerUser: true,
		Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 20},
	})
	user := newUser()
	price := e.offerFor(user, l).Promotions[l.ID]["CNY"]
	if price.PromotionID != promo.ID || price.AmountCents != 2000 || price.Name != "首单八折" {
		t.Fatalf("商品列表的优惠价：%+v", price)
	}
	o := e.order(user, l, 2)
	if o.ListAmountCents != 5000 || o.DiscountCents != 1000 || o.AmountCents != 4000 || o.PromotionID != promo.ID {
		t.Fatalf("两件各减 500：%+v", o)
	}
	e.payOrder(o)
	if _, ok := e.offerFor(user, l).Promotions[l.ID]; ok {
		t.Fatal("用过之后不再显示")
	}
	e.promotion(domain.Promotion{Name: "码", Code: "ONCE", ProductIDs: []string{p.ID}, OncePerUser: true,
		Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 5}})
	if _, err := e.orderWith(user, l, 1, "ONCE"); err != nil {
		t.Fatal(err)
	}
	_, err := e.orderWith(user, l, 1, "ONCE")
	wantIs(t, err, domain.ErrPromotionUsed)
	if again := e.order(user, l, 1); again.AmountCents != 2500 || again.PromotionID != "" {
		t.Fatalf("恢复原价：%+v", again)
	}
}

// 优惠码：要输入才用；按币种减固定金额或卖固定价格，减不了钱、码不对时下单失败；同一个 Idempotency-Key 换了优惠码算参数不同。
func TestPromotion_Code(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(proMonthCard())
	l := e.listing(p, 5800)
	e.promotion(domain.Promotion{
		Name: "直播间", Code: "live10", ProductIDs: []string{p.ID},
		Discount: domain.Discount{Type: domain.DiscountAmount, Amounts: map[string]int64{"CNY": 1000}},
	})
	e.promotion(domain.Promotion{
		Name: "美元专享", Code: "USONLY", ProductIDs: []string{p.ID},
		Discount: domain.Discount{Type: domain.DiscountFixedPrice, Amounts: map[string]int64{"USD": 500}},
	})
	user := newUser()
	if item := e.offerFor(user, l); item.Promotions != nil {
		t.Fatalf("优惠码不自动适用：%+v", item.Promotions)
	}
	o, err := e.orderWith(user, l, 1, " Live10 ")
	if err != nil {
		t.Fatal(err)
	}
	if o.AmountCents != 4800 || o.PromotionCode != "LIVE10" {
		t.Fatalf("减 10 元：%+v", o)
	}
	_, err = e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: o.IdempotencyKey, Client: webClient})
	wantIs(t, err, domain.ErrIdempotencyKeyReused)
	e.payOrder(o)
	_, err = e.orderWith(user, l, 1, "LIVE10")
	if err != nil {
		t.Fatalf("不限每人一次：%v", err)
	}
	_, err = e.orderWith(user, l, 1, "NOPE")
	wantIs(t, err, domain.ErrPromotionInvalid)
	_, err = e.orderWith(user, l, 1, "USONLY")
	wantIs(t, err, domain.ErrPromotionInvalid)
}

// 总次数：下单预占，用完后下单失败；没付款的订单关单后名额还回去。
func TestPromotion_TotalLimitReleasedOnClose(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(proMonthCard())
	l := e.listing(p, 5800)
	promo := e.promotion(domain.Promotion{
		Name: "限量", Code: "ONLY1", ProductIDs: []string{p.ID}, TotalLimit: 1,
		Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 50},
	})
	first, err := e.orderWith(newUser(), l, 1, "ONLY1")
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.orderWith(newUser(), l, 1, "ONLY1")
	wantIs(t, err, domain.ErrPromotionExhausted)

	e.advance(time.Hour)
	if _, err := e.svc.CloseExpiredOrders(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.GetPromotion(ctx, promo.ID); got.Used != 0 {
		t.Fatalf("关单释放名额：%+v", got)
	}
	if e.orderStatus(first) != domain.OrderClosed {
		t.Fatal("订单已关闭")
	}
	if _, err := e.orderWith(newUser(), l, 1, "ONLY1"); err != nil {
		t.Fatalf("名额还回去了：%v", err)
	}
}

// 关单后才收到支付：照常入账，重新占用名额（不看上限，钱已经按优惠价收了）。
func TestPromotion_PaidAfterClose(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(proMonthCard())
	l := e.listing(p, 5800)
	promo := e.promotion(domain.Promotion{
		Name: "限量", Code: "ONLY1", ProductIDs: []string{p.ID}, TotalLimit: 1,
		Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 50},
	})
	o, err := e.orderWith(newUser(), l, 1, "ONLY1")
	if err != nil {
		t.Fatal(err)
	}
	e.advance(time.Hour)
	if _, err := e.svc.CloseExpiredOrders(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.orderWith(newUser(), l, 1, "ONLY1"); err != nil {
		t.Fatal(err)
	}
	e.payOrder(o)
	if got, _ := e.svc.GetPromotion(ctx, promo.ID); got.Used != 2 {
		t.Fatalf("关单后的支付重新占用：%+v", got)
	}
}

// 优惠赠送：支付成功时另发一笔 bonus 额度；全额退款时作废剩余。
func TestPromotion_BonusRevokedOnFullRefund(t *testing.T) {
	e := newEnv(t)
	p := e.product(proMonthCard())
	l := e.listing(p, 5800)
	e.promotion(domain.Promotion{
		Name: "首月送积分", ProductIDs: []string{p.ID},
		Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 10},
		Bonus:    &domain.Bonus{Key: "bonus_credits", Amount: 1000, ValidFor: "P30D"},
	})
	user := newUser()
	o := e.order(user, l, 1)
	e.payOrder(o)
	if b := e.balance(user, "bonus_credits"); b.ByKind[domain.BucketBonus] != 1000 || !b.NextExpiry.At.Equal(e.clock.AddDate(0, 0, 30)) {
		t.Fatalf("赠送：%+v", b)
	}
	e.refund(o, o.AmountCents, 0)
	if b := e.balance(user, "bonus_credits"); b.Total != 0 {
		t.Fatalf("全额退款作废赠送：%+v", b)
	}
}

// 资格：声明式条件（档位、端）和业务规则都满足才适用；升级补差价的订单不用优惠。
func TestPromotion_Conditions(t *testing.T) {
	e := newEnv(t)
	vip := map[string]bool{}
	e.svc.AddEligibilityRule("vip", func(_ context.Context, q domain.EligibilityQuery) (bool, error) { return vip[q.UserID], nil })
	addon := addon2000()
	addon.PurchaseRequires = nil
	ap := e.product(addon)
	al := e.listing(ap, 2500)
	pro := e.listing(e.product(proMonthCard()), 5800)
	maxCard := e.listing(e.product(maxMonthCard()), 9800)
	e.promotion(domain.Promotion{
		Name: "Pro 用户加油包八折", ProductIDs: []string{ap.ID, maxCard.ProductID},
		Discount:   domain.Discount{Type: domain.DiscountPercent, Percent: 20},
		Conditions: domain.PromotionConditions{MinTier: &domain.Requirement{Group: "plan", MinTierLevel: 2}, Platforms: []string{"web"}, Rules: []string{"vip"}},
	})
	user := newUser()
	if e.offerFor(user, al).Promotions != nil {
		t.Fatal("没有档位")
	}
	e.buy(user, pro, 1)
	if e.offerFor(user, al).Promotions != nil {
		t.Fatal("业务规则不通过")
	}
	vip[user] = true
	if e.offerFor(user, al).Promotions == nil {
		t.Fatal("都满足")
	}
	if item := e.offerFor(user, maxCard); item.Upgrades[maxCard.ID] == nil || item.Promotions != nil {
		t.Fatalf("有升级报价的币种不用优惠：%+v %+v", item.Upgrades, item.Promotions)
	}
}

func TestPromotion_Validation(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(proMonthCard())
	ok := domain.Promotion{Name: "x", ProductIDs: []string{p.ID}, Status: domain.PromotionActive, Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 10}}
	for name, mutate := range map[string]func(*domain.Promotion){
		"百分比超过 99": func(v *domain.Promotion) { v.Discount.Percent = 100 },
		"减金额没写币种":  func(v *domain.Promotion) { v.Discount = domain.Discount{Type: domain.DiscountAmount} },
		"商品不存在":    func(v *domain.Promotion) { v.ProductIDs = []string{newUser()} },
		"规则没登记":    func(v *domain.Promotion) { v.Conditions.Rules = []string{"nope"} },
		"优惠码太短":    func(v *domain.Promotion) { v.Code = "A" },
	} {
		v := ok
		mutate(&v)
		if err := e.svc.CreatePromotion(ctx, &v); err == nil {
			t.Errorf("%s：应当拒绝", name)
		}
	}
	dup := ok
	dup.Code = "SAME"
	if err := e.svc.CreatePromotion(ctx, &dup); err != nil {
		t.Fatal(err)
	}
	again := ok
	again.Code = "same"
	wantIs(t, e.svc.CreatePromotion(ctx, &again), domain.ErrPromotionCodeTaken)
}

// 赠送按下单时的快照发放：下单后、付款前修改或去掉优惠的赠送，不影响这笔订单。
func TestPromotion_BonusSnapshotAtOrder(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(proMonthCard())
	l := e.listing(p, 5800)
	promo := e.promotion(domain.Promotion{
		Name: "送积分", ProductIDs: []string{p.ID},
		Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 10},
		Bonus:    &domain.Bonus{Key: "bonus_credits", Amount: 1000},
	})
	user := newUser()
	o := e.order(user, l, 1)
	promo.Bonus = &domain.Bonus{Key: "bonus_credits", Amount: 1}
	if err := e.svc.UpdatePromotion(ctx, promo); err != nil {
		t.Fatal(err)
	}
	e.payOrder(o)
	if b := e.balance(user, "bonus_credits"); b.Total != 1000 {
		t.Fatalf("按下单时的赠送：%+v", b)
	}
}

// 客户端的地区一律是大写代码，后台填成小写或带空白的地区也要匹配上。
func TestPromotion_RegionsMatchClientRegionRegardlessOfCase(t *testing.T) {
	e := newEnv(t)
	addon := addon2000()
	addon.PurchaseRequires = nil
	p := e.product(addon)
	l := &domain.Listing{ProductID: p.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		Audience: domain.Audience{Regions: []string{" cn"}}, Prices: []domain.Price{{Currency: "CNY", AmountCents: 2500}}}
	if err := e.svc.CreateListing(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	promo := e.promotion(domain.Promotion{Name: "国内八折", ProductIDs: []string{p.ID},
		Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 20}, Conditions: domain.PromotionConditions{Regions: []string{"cn"}}})
	cat, err := e.svc.Catalog(t.Context(), newUser(), domain.ClientContext{Platform: "web", Version: "abc1234", Region: "CN"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Addons) != 1 || len(cat.Addons[0].Listings) != 1 || cat.Addons[0].Listings[0].ID != l.ID {
		t.Fatalf("地区 cn 的上架项对 CN 的客户端可见：%+v", cat.Addons)
	}
	if got := cat.Addons[0].Promotions[l.ID]["CNY"]; got.PromotionID != promo.ID {
		t.Fatalf("地区 cn 的优惠对 CN 的客户端适用：%+v", cat.Addons[0].Promotions)
	}
}
