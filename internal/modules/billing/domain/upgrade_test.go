package domain_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
)

func ultraMonthCard() domain.Product {
	return domain.Product{
		Code: "plan_ultra_card", Kind: domain.ProductNonRenewing, Title: "Ultra 月卡", Period: "P1M",
		Grants: []domain.Grant{
			{Type: domain.GrantTier, Group: "plan", Level: 4},
			{Type: domain.GrantQuota, Key: "credits", Amount: 50000, Per: "P1M"},
		},
	}
}

// upgradeEnv：1 月 15 日买 Pro 月卡（58 元，到 2 月 15 日），1 月 25 日（剩 21/31）可以升级到 Max（98 元）。
func upgradeEnv(t *testing.T) (e *env, user string, pro, maxCard *domain.Listing, card *domain.Order) {
	e = newEnv(t)
	pro = e.listing(e.product(proMonthCard()), 5800)
	maxCard = e.listing(e.product(maxMonthCard()), 9800)
	user = newUser()
	card = e.buy(user, pro, 1)
	e.advance(10 * day)
	return e, user, pro, maxCard, card
}

func (e *env) offerFor(user string, l *domain.Listing) domain.CatalogItem {
	e.t.Helper()
	cat, err := e.svc.Catalog(e.t.Context(), user, webClient)
	if err != nil {
		e.t.Fatal(err)
	}
	items := cat.Addons
	for _, g := range cat.Groups {
		items = append(items, g.Tiers...)
	}
	for _, it := range items {
		if slices.ContainsFunc(it.Listings, func(x *domain.Listing) bool { return x.ID == l.ID }) {
			return it
		}
	}
	e.t.Fatalf("商品列表里没有上架项 %s", l.ID)
	return domain.CatalogItem{}
}

// 差价 = (98 − 58) × 剩余 21/31，向上取整到分；入账后档位到 Pro 卡结束都是 Max，额度按差额补当前周期的剩余部分。
func TestUpgrade_PricesRemainingAndOverlays(t *testing.T) {
	e, user, _, maxCard, _ := upgradeEnv(t)
	item := e.offerFor(user, maxCard)
	quote := item.Upgrades[maxCard.ID]["CNY"]
	if item.Relation != domain.RelationUpgrade || quote != 2710 {
		t.Fatalf("⌈4000 × 21/31⌉ = 2710：%s %+v", item.Relation, item.Upgrades)
	}
	o := e.buy(user, maxCard, 1)
	if o.Kind != domain.OrderKindUpgrade || o.AmountCents != 2710 || o.ListAmountCents != 9800 {
		t.Fatalf("升级订单：%+v", o)
	}
	if lvl, until := e.tier(user, "plan"), e.planUntil(user); lvl != 3 || !until.Equal(date(2, 15)) {
		t.Fatalf("Max 到 Pro 卡结束：%d %s", lvl, until)
	}
	// 当前周期补差额 (20000 − 5000) × 21/31 向上取整，与 Pro 的周期桶同时到期。
	if b := e.balance(user, "credits"); b.Total != 5000+10162 || !b.NextExpiry.At.Equal(date(2, 15)) {
		t.Fatalf("补差桶：%+v", b)
	}
}

// 验收（修订 41、46）：升到 Max 之后 ① Pro 不可买；② 买 Max 接在升级时段结束之后；④ 整段到期后都没有了，可以重新买 Pro。
func TestUpgrade_Acceptance(t *testing.T) {
	e, user, pro, maxCard, _ := upgradeEnv(t)
	ctx := t.Context()
	e.buy(user, maxCard, 1)
	if _, err := e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: pro.ID, IdempotencyKey: newUser(), Client: webClient}); !errors.Is(err, domain.ErrPlanChangeUnsupported) {
		t.Fatalf("① 升级后不能再买 Pro：%v", err)
	}
	m := e.buy(user, maxCard, 1)
	if m.Kind != domain.OrderKindPurchase || !e.planUntil(user).Equal(date(3, 15)) {
		t.Fatalf("② 同档位的 Max 卡接在升级时段之后：%+v %s", m, e.planUntil(user))
	}
	e.at(date(3, 15))
	if _, err := e.svc.RefreshDueEntitlements(ctx); err != nil {
		t.Fatal(err)
	}
	if lvl := e.tier(user, "plan"); lvl != 0 {
		t.Fatalf("④ 整段到期：%d", lvl)
	}
	if o := e.buy(user, pro, 1); o.Kind != domain.OrderKindPurchase {
		t.Fatalf("④ 可以重新买 Pro：%+v", o)
	}
}

// 验收 ③：退掉升级订单，档位回到 Pro，不用恢复任何东西；升级的补差桶作废，Pro 的额度不受影响。
func TestUpgrade_RefundUpgradeFallsBack(t *testing.T) {
	e, user, _, maxCard, _ := upgradeEnv(t)
	u := e.buy(user, maxCard, 1)
	if _, err := e.refundOrder(u, 0, "k"); err != nil {
		t.Fatal(err)
	}
	if err := e.processRefunds(); err != nil {
		t.Fatal(err)
	}
	if lvl, until := e.tier(user, "plan"), e.planUntil(user); lvl != 2 || !until.Equal(date(2, 15)) {
		t.Fatalf("回到 Pro：%d %s", lvl, until)
	}
	if b := e.balance(user, "credits"); b.Total != 5000 {
		t.Fatalf("只剩 Pro 的周期额度：%+v", b)
	}
}

// 升级作用于整段连续时长：两张 Pro 卡都升；退掉第一张卡时，它上面的升级联动收回、按剩余时长退差价，第二张卡连同它上面
// 的升级一起前移。
func TestUpgrade_CardRefundCascadesAndMovesOverlay(t *testing.T) {
	e := newEnv(t)
	pro := e.listing(e.product(proMonthCard()), 5800)
	maxCard := e.listing(e.product(maxMonthCard()), 9800)
	user := newUser()
	first := e.buy(user, pro, 1)
	e.buy(user, pro, 1)
	e.advance(10 * day)
	u := e.buy(user, maxCard, 1)
	if u.AmountCents != 2710+4000 || !e.planUntil(user).Equal(date(3, 15)) {
		t.Fatalf("两张卡：⌈4000 × 21/31⌉ + 4000：%d，Max 到 3 月 15 日：%s", u.AmountCents, e.planUntil(user))
	}
	e.advance(day)
	if _, err := e.refundOrder(first, 0, "k"); err != nil {
		t.Fatal(err)
	}
	if err := e.processRefunds(); err != nil {
		t.Fatal(err)
	}
	if lvl, until := e.tier(user, "plan"), e.planUntil(user); lvl != 3 || !until.Equal(date(2, 26)) {
		t.Fatalf("第二张卡和它的升级前移到现在（1 月 26 日）起一个月：%d %s", lvl, until)
	}
	var cascade *domain.Refund
	for _, r := range e.store.Refunds() {
		if r.OrderID == u.ID {
			cascade = r
		}
	}
	// 第一张卡上那一段的差价 2710 按剩余 20/21 折算，向下取整。
	if cascade == nil || cascade.Initiator != domain.RefundBySystem || cascade.AmountCents != 2580 || cascade.Status != domain.RefundSucceeded {
		t.Fatalf("联动退差价：%+v", cascade)
	}
	if got := e.paidOrder(u); got.RefundedCents != 2580 {
		t.Fatalf("升级订单部分退款，第二张卡上的升级保留：%+v", got)
	}
}

// 升级的升级：Pro → Max → Ultra，按卡上已有的升级算差价；原卡被收回时沿依赖一路收回。
func TestUpgrade_ChainedUpgradesCascade(t *testing.T) {
	e, user, _, maxCard, card := upgradeEnv(t)
	ultra := e.listing(e.product(ultraMonthCard()), 19800)
	e.buy(user, maxCard, 1)
	u2 := e.buy(user, ultra, 1)
	if u2.Kind != domain.OrderKindUpgrade || u2.AmountCents != 6775 {
		t.Fatalf("⌈(198 − 98) × 21/31⌉ = 6775：%+v", u2)
	}
	if lvl := e.tier(user, "plan"); lvl != 4 {
		t.Fatalf("Ultra：%d", lvl)
	}
	if _, err := e.refundOrder(card, 0, "k"); err != nil {
		t.Fatal(err)
	}
	if err := e.processRefunds(); err != nil {
		t.Fatal(err)
	}
	if lvl := e.tier(user, "plan"); lvl != 0 {
		t.Fatalf("Pro 卡退掉后 Max、Ultra 的升级一起收回：%d", lvl)
	}
	var system int
	for _, r := range e.store.Refunds() {
		if r.Initiator == domain.RefundBySystem && r.Status == domain.RefundSucceeded {
			system++
		}
	}
	if system != 2 || e.balance(user, "credits").Total != 0 {
		t.Fatalf("两笔升级各退剩余的差价，额度全部作废：%d %+v", system, e.balance(user, "credits"))
	}
}

// 下单后、付款前依赖的卡被退款：入账时不发放，记待处理，系统全额退款。
func TestUpgrade_InvalidAtPayment(t *testing.T) {
	e, user, _, maxCard, card := upgradeEnv(t)
	ctx := t.Context()
	u := e.order(user, maxCard, 1)
	if _, err := e.refundOrder(card, 0, "k"); err != nil {
		t.Fatal(err)
	}
	if err := e.processRefunds(); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ConfirmPayment(ctx, "wechatpay", u.ID, e.paidBy(u, "txn-u")); err != nil {
		t.Fatal(err)
	}
	if err := e.processRefunds(); err != nil {
		t.Fatal(err)
	}
	if lvl := e.tier(user, "plan"); lvl != 0 || !slices.Contains(e.issueKinds(), domain.IssueUpgradeInvalid) {
		t.Fatalf("不发放、记待处理：%d %v", lvl, e.issueKinds())
	}
	if got := e.paidOrder(u); got.RefundedCents != u.AmountCents {
		t.Fatalf("全额退款：%+v", got)
	}
}

// 计费周期不同（月卡升年卡）不给升级报价，按普通购买并行。
func TestUpgrade_DifferentPeriodIsPurchase(t *testing.T) {
	e, user, _, _, _ := upgradeEnv(t)
	year := maxMonthCard()
	year.Code, year.Period = "plan_max_year", "P1Y"
	l := e.listing(e.product(year), 98000)
	if item := e.offerFor(user, l); item.Upgrades[l.ID] != nil {
		t.Fatalf("没有升级报价：%+v", item.Upgrades)
	}
	if o := e.buy(user, l, 1); o.Kind != domain.OrderKindPurchase || o.AmountCents != 98000 {
		t.Fatalf("普通购买：%+v", o)
	}
	if until := e.planUntil(user); !until.Equal(time.Date(2027, 1, 25, 10, 0, 0, 0, shanghai)) {
		t.Fatalf("年卡从现在开始：%s", until)
	}
}
