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
	p := e.product(basicMonthCard())
	l := e.listing(p, 2500)
	promo := e.promotion(domain.Promotion{
		Name: "首单八折", ProductIDs: []string{p.ID}, OncePerUser: true,
		Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 20},
	})
	user := newUser()
	price := e.offerFor(user, l).Promotions[l.ID]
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

// 优惠码：要输入才用；每件减固定金额，码不对时下单失败；同一个 Idempotency-Key 换了优惠码算参数不同。
func TestPromotion_Code(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(proMonthCard())
	l := e.listing(p, 5800)
	e.promotion(domain.Promotion{
		Name: "直播间", Code: "live10", ProductIDs: []string{p.ID},
		Discount: domain.Discount{Type: domain.DiscountAmount, AmountCents: 1000},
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
	if _, err := e.runOrderSweep(); err != nil {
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
	if _, err := e.runOrderSweep(); err != nil {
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

func TestPromotion_Validation(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(proMonthCard())
	ok := domain.Promotion{Name: "x", ProductIDs: []string{p.ID}, Status: domain.PromotionActive, Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 10}}
	for name, mutate := range map[string]func(*domain.Promotion){
		"百分比超过 99": func(v *domain.Promotion) { v.Discount.Percent = 100 },
		"减金额没写金额":  func(v *domain.Promotion) { v.Discount = domain.Discount{Type: domain.DiscountAmount} },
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

// 优惠只适用于会员卡：订阅只在商店卖，价格和优惠在商店里设置；新建、编辑选了订阅商品都拒绝。
func TestPromotion_RejectsSubscriptionProducts(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	card := e.product(proMonthCard())
	sub := e.product(domain.Product{Code: "pro_sub", Kind: domain.ProductSubscription, Title: "订阅", Level: 2})
	v := domain.Promotion{Name: "x", ProductIDs: []string{card.ID, sub.ID}, Status: domain.PromotionActive,
		Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 10}}
	err := e.svc.CreatePromotion(ctx, &v)
	wantIs(t, err, domain.ErrPromotionProductNotCard)
	wantCode(t, err, "promotion_product_not_card")
	ok := e.promotion(domain.Promotion{Name: "y", ProductIDs: []string{card.ID}, Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 10}})
	ok.ProductIDs = append(ok.ProductIDs, sub.ID)
	wantIs(t, e.svc.UpdatePromotion(ctx, ok), domain.ErrPromotionProductNotCard)
}

// 资格：声明式条件（会员级别、端）和业务规则都满足才适用（“会员专享价”）。
func TestPromotion_Conditions(t *testing.T) {
	e := newEnv(t)
	vip := map[string]bool{}
	e.svc.AddEligibilityRule(domain.Definition{Name: "vip", Title: "VIP 用户"}, func(_ context.Context, q domain.EligibilityQuery) (bool, error) { return vip[q.UserID], nil })
	pro := e.listing(e.product(proMonthCard()), 5800)
	maxCard := e.listing(e.product(maxMonthCard()), 9800)
	e.promotion(domain.Promotion{
		Name: "会员升级八折", ProductIDs: []string{maxCard.ProductID},
		Discount:   domain.Discount{Type: domain.DiscountPercent, Percent: 20},
		Conditions: domain.Conditions{MinLevel: 2, Platforms: []string{"web"}, Rules: []string{"vip"}},
	})
	user := newUser()
	if e.offerFor(user, maxCard).Promotions != nil {
		t.Fatal("没有会员")
	}
	e.buy(user, pro, 1)
	if e.offerFor(user, maxCard).Promotions != nil {
		t.Fatal("业务规则不通过")
	}
	vip[user] = true
	if e.offerFor(user, maxCard).Promotions == nil {
		t.Fatal("都满足")
	}
}
