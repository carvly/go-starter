package domain_test

import (
	"slices"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/events"
)

// refund 按一次退款收回订单发放的权益：amount 是这次退的金额，refunded 是之前已经退过的。
func (e *env) refund(o *domain.Order, amount, refunded int64) {
	e.t.Helper()
	e.reclaim(o, domain.Reclaim{AmountCents: amount, OutstandingCents: o.AmountCents - refunded, PaidCents: o.AmountCents})
}

func (e *env) reclaim(o *domain.Order, r domain.Reclaim) {
	e.t.Helper()
	if err := e.svc.Reclaim(e.t.Context(), o.ID, r); err != nil {
		e.t.Fatalf("Reclaim: %v", err)
	}
}

func (e *env) planUntil(user string) time.Time {
	e.t.Helper()
	es, err := e.svc.Entitlements(e.t.Context(), user)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, x := range es {
		if x.Type == domain.EntitlementTier && x.Name == "plan" && x.ValidUntil != nil {
			return *x.ValidUntil
		}
	}
	e.t.Fatalf("没有有效的档位：%+v", es)
	return time.Time{}
}

func date(month time.Month, d int) time.Time { return time.Date(2026, month, d, 10, 0, 0, 0, shanghai) }

// 全额退掉正在用的卡：档位截到现在，额度作废；后面还没开始的卡前移到现在，立即发它的第一个周期，链上不留空档。
func TestReclaim_FullRefundMovesLaterCardsForward(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(proMonthCard()), 5800)
	user := newUser()
	first := e.buy(user, l, 1)
	e.buy(user, l, 2)
	if got := e.planUntil(user); !got.Equal(date(4, 15)) {
		t.Fatalf("三个月首尾相接到 4 月 15 日：%s", got)
	}
	e.advance(10 * day)
	events0 := len(e.pub.Events)

	e.refund(first, first.AmountCents, 0)
	if lvl, until := e.tier(user, "plan"), e.planUntil(user); lvl != 2 || !until.Equal(date(3, 25)) {
		t.Fatalf("后面的两个月从现在（1 月 25 日）开始，到 3 月 25 日：%d %s", lvl, until)
	}
	if len(e.pub.Events) != events0 {
		t.Errorf("级别没变（一直是 Pro），不发事件：%+v", e.pub.Events[events0:])
	}
	b := e.balance(user, "credits")
	if b.Total != 5000 || !b.NextExpiry.At.Equal(date(2, 25)) {
		t.Fatalf("退掉的卡的额度作废，前移的卡立即发第一个周期，2 月 25 日到期：%+v", b)
	}
	logs, err := e.svc.ReclaimLogsBySource(ctx, domain.SourceOrder, first.ID)
	if err != nil || len(logs) != 1 || !slices.ContainsFunc(logs[0].Items, func(item domain.ReclaimItem) bool {
		return item.Kind == "segment_moved" && item.StartsAt != nil && item.StartsAt.Equal(e.clock)
	}) {
		t.Fatalf("前移到当前时刻的时段也留记录：%+v %v", logs, err)
	}
	// 之后每一刻都有周期额度，到 3 月 25 日结束；退掉的卡不再发放。
	for e.clock.Before(date(3, 25)) {
		if _, err := e.svc.IssueDueAllowances(ctx); err != nil {
			t.Fatal(err)
		}
		if b := e.balance(user, "credits"); b.ByKind[domain.BucketPeriod] != 5000 {
			t.Fatalf("%s 周期额度 = %d", e.clock.Format(time.DateTime), b.ByKind[domain.BucketPeriod])
		}
		e.advance(6 * time.Hour)
	}
	if lvl := e.tier(user, "plan"); lvl != 0 {
		t.Errorf("3 月 25 日之后没有档位：%d", lvl)
	}
}

// 退掉一张还没开始的卡：删除它的时段和发放计划，排在它后面的卡前移，正在用的卡不受影响。
func TestReclaim_PendingCardRefunded(t *testing.T) {
	e := newEnv(t)
	l := e.listing(e.product(proMonthCard()), 5800)
	user := newUser()
	e.buy(user, l, 1)
	second := e.buy(user, l, 1)
	e.buy(user, l, 1)
	e.advance(10 * day)

	e.refund(second, second.AmountCents, 0)
	if until := e.planUntil(user); !until.Equal(date(3, 15)) {
		t.Fatalf("第三张接在第一张后面，到 3 月 15 日：%s", until)
	}
	if b := e.balance(user, "credits"); b.Total != 5000 || !b.NextExpiry.At.Equal(date(2, 15)) {
		t.Fatalf("正在用的卡的额度不受影响：%+v", b)
	}
	e.at(date(2, 15))
	if n, err := e.svc.IssueDueAllowances(t.Context()); err != nil || n != 1 {
		t.Fatalf("2 月 15 日只有第三张卡的计划开始发放：%d %v", n, err)
	}
}

// 不同档位并行：退掉 Max 后回到 Pro，发布原因为 refund 的事件；Pro 的额度不受影响。
func TestReclaim_HigherTierRevokedFallsBack(t *testing.T) {
	e := newEnv(t)
	e.pay.FixedAmount = true
	pro := e.listing(e.product(proMonthCard()), 5800)
	maxCard := e.listing(e.product(maxMonthCard()), 9800)
	user := newUser()
	e.buy(user, pro, 1)
	e.advance(5 * day)
	m := e.buy(user, maxCard, 1)

	e.refund(m, m.AmountCents, 0)
	if lvl := e.tier(user, "plan"); lvl != 2 {
		t.Fatalf("退掉 Max 后回到 Pro：%d", lvl)
	}
	last := e.pub.Events[len(e.pub.Events)-1]
	if last.Level != 2 || last.PreviousLevel != 3 || last.Reason != events.ReasonRefund {
		t.Fatalf("事件 = %+v", last)
	}
	if b := e.balance(user, "credits"); b.Total != 5000 {
		t.Fatalf("Max 的额度作废，Pro 的保留：%+v", b)
	}
}

// 部分退款：档位保留；revoke_remaining 的额度保留；渠道要求收回时不看声明。
func TestReclaim_PartialRefund(t *testing.T) {
	e := newEnv(t)
	l := e.listing(e.product(proMonthCard()), 5800)
	user := newUser()
	o := e.buy(user, l, 1)

	e.refund(o, 1000, 0)
	if lvl := e.tier(user, "plan"); lvl != 2 || e.balance(user, "credits").Total != 5000 {
		t.Fatalf("部分退款保留档位和额度：%d %+v", lvl, e.balance(user, "credits"))
	}
	e.reclaim(o, domain.Reclaim{AmountCents: 1000, OutstandingCents: 4800, PaidCents: 5800, RevokesAccess: true})
	if lvl := e.tier(user, "plan"); lvl != 0 || e.balance(user, "credits").Total != 0 {
		t.Fatalf("渠道要求收回时一律收回：%d %+v", lvl, e.balance(user, "credits"))
	}
}

// 加油包的额度策略：只收回剩余，用掉的不追扣、不形成欠额；prorate 按这次退款占未退金额的比例扣减，累计全额时扣完。
func TestReclaim_QuotaPolicies(t *testing.T) {
	e, user := ledgerEnv(t)
	addon := e.findProduct("addon_credits_2000")
	prorated := addon2000()
	prorated.Code, prorated.Grants[0].OnRefund = "addon_prorated", domain.RefundProrate
	o := e.buy(user, e.listing(e.product(prorated), 2000), 1)
	before := e.balance(user, "credits").ByKind[domain.BucketAddon]

	e.refund(o, 500, 0)
	if got := e.balance(user, "credits").ByKind[domain.BucketAddon]; got != before-500 {
		t.Fatalf("退 1/4，剩余 2000 扣掉 500：%d → %d", before, got)
	}
	e.refund(o, 1500, 500)
	if got := e.balance(user, "credits").ByKind[domain.BucketAddon]; got != before-2000 {
		t.Fatalf("累计全额，剩余扣完：%d → %d", before, got)
	}

	// 默认的 revoke_remaining：加油包先到期、先扣，用掉 1500 后全额退款，只作废剩下的 500，没有欠额。
	var addonOrder *domain.Order
	os, _, _ := e.svc.Orders(t.Context(), user, "", 10)
	for _, x := range os {
		if x.ProductID == addon.ID {
			addonOrder = x
		}
	}
	e.use(user, 1500, e.clock)
	e.refund(addonOrder, addonOrder.AmountCents, 0)
	b := e.balance(user, "credits")
	if b.ByKind[domain.BucketAddon] != 0 || b.Debt != 0 || b.Total != 5000+300 {
		t.Fatalf("只剩周期额度和充值，没有欠额：%+v", b)
	}
}

// 充值按退款金额占实付的比例折算额度（向上取整），从这笔充值的剩余里扣，不够只扣到 0。
func TestReclaim_TopupRefundsByAmount(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	o := e.buy(user, e.listing(e.product(topup100()), 100), 3)
	e.refund(o, 101, 0)
	if got := e.balance(user, "credits").Total; got != 300-101 {
		t.Fatalf("实付 300 分、300 credits，退 101 分扣 ⌈101/300×300⌉ = 101 credits：%d", got)
	}
	e.refund(o, 199, 101)
	if got := e.balance(user, "credits").Total; got != 0 {
		t.Fatalf("累计全额时剩余作废：%d", got)
	}
}

// 消耗型商品上带时长的功能开关也接链：退掉前一段，后一段前移。
func TestReclaim_TimedFeatureMovesForward(t *testing.T) {
	e := newEnv(t)
	pass := domain.Product{
		Code: "export_pass", Kind: domain.ProductConsumable, Title: "导出 30 天",
		Grants: []domain.Grant{{Type: domain.GrantFeature, Key: "export_pdf", Duration: "P30D"}},
	}
	l := e.listing(e.product(pass), 900)
	user := newUser()
	first := e.buy(user, l, 1)
	e.buy(user, l, 1)
	e.advance(3 * day)
	e.refund(first, first.AmountCents, 0)
	es, err := e.svc.Entitlements(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(es, func(x domain.Entitlement) bool { return x.Name == "export_pdf" })
	if i < 0 || !es[i].ValidUntil.Equal(e.clock.AddDate(0, 0, 30)) {
		t.Fatalf("第二段从现在开始 30 天：%+v", es)
	}
}

// 退掉一张还没开始、档位收回而功能保留（keep）的卡：功能留在原位，档位和周期额度不能因为卡前移而复活。
func TestReclaim_PendingCardKeepsOnlySurvivingGrants(t *testing.T) {
	e := newEnv(t)
	p := proMonthCard()
	p.Grants[1].OnRefund = domain.RefundKeep
	l := e.listing(e.product(p), 5800)
	user := newUser()
	e.buy(user, l, 1)
	second := e.buy(user, l, 1)
	e.advance(10 * day)
	e.refund(second, second.AmountCents, 0)
	if until := e.planUntil(user); !until.Equal(date(2, 15)) {
		t.Fatalf("档位只到第一张卡结束：%s", until)
	}
	es, err := e.svc.Entitlements(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(es, func(x domain.Entitlement) bool { return x.Name == "export_pdf" })
	if i < 0 || !es[i].ValidUntil.Equal(date(3, 15)) {
		t.Fatalf("保留的功能开关仍到 3 月 15 日：%+v", es)
	}
	e.at(date(2, 15))
	if n, err := e.svc.IssueDueAllowances(t.Context()); err != nil || n != 0 {
		t.Fatalf("退掉的卡不再发周期额度：%d %v", n, err)
	}
}

// 三张卡，全额退掉中间那张（档位收回、功能保留）：每条权益链各自接链。档位：第三张前移接在第一张后面；功能：第二张保留的
// 那段不动，第三张接在它后面；周期额度跟着第三张的档位时段。之后再买的卡在两条链上也都接在最后。
func TestReclaim_MixedPolicyKeepsChainsApart(t *testing.T) {
	e := newEnv(t)
	p := proMonthCard()
	p.Grants[1].OnRefund = domain.RefundKeep
	l := e.listing(e.product(p), 5800)
	user := newUser()
	e.buy(user, l, 1)
	second := e.buy(user, l, 1)
	e.buy(user, l, 1)
	e.advance(10 * day)
	e.refund(second, second.AmountCents, 0)
	featureUntil := func() time.Time {
		es, err := e.svc.Entitlements(t.Context(), user)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(es, func(x domain.Entitlement) bool { return x.Name == "export_pdf" })
		if i < 0 {
			t.Fatalf("没有功能开关：%+v", es)
		}
		return *es[i].ValidUntil
	}
	if until := e.planUntil(user); !until.Equal(date(3, 15)) {
		t.Fatalf("档位：第一张 + 第三张，到 3 月 15 日：%s", until)
	}
	if until := featureUntil(); !until.Equal(date(4, 15)) {
		t.Fatalf("功能：三张都还在（第二张保留），到 4 月 15 日：%s", until)
	}
	detail, err := e.svc.OrderDetail(t.Context(), second.ID)
	if err != nil || len(detail.ReclaimLogs) != 1 {
		t.Fatalf("收回记录：%+v %v", detail, err)
	}
	var tierMoved, featureMoved *domain.ReclaimItem
	for i := range detail.ReclaimLogs[0].Items {
		item := &detail.ReclaimLogs[0].Items[i]
		if item.Kind != "segment_moved" {
			continue
		}
		if item.Type == domain.EntitlementTier && item.StartsAt.Equal(date(2, 15)) {
			tierMoved = item
		}
		if item.Type == domain.EntitlementFeature && item.StartsAt.Equal(date(3, 15)) {
			featureMoved = item
		}
	}
	if tierMoved == nil || featureMoved == nil {
		t.Fatalf("档位链和功能链分别记录前移：%+v", detail.ReclaimLogs[0].Items)
	}
	e.buy(user, l, 1)
	if until, f := e.planUntil(user), featureUntil(); !until.Equal(date(4, 15)) || !f.Equal(date(5, 15)) {
		t.Fatalf("再买一张：档位到 4 月 15 日、功能到 5 月 15 日：%s %s", until, f)
	}
	for _, c := range []struct {
		at   time.Time
		want int
	}{{date(2, 15), 1}, {date(3, 15), 1}, {date(4, 15), 0}} {
		e.at(c.at)
		if n, err := e.svc.IssueDueAllowances(t.Context()); err != nil || n != c.want {
			t.Fatalf("%s 开始发放的计划 %d 个，want %d：%v", c.at.Format(time.DateOnly), n, c.want, err)
		}
		if c.want == 1 {
			if b := e.balance(user, "credits"); !b.NextExpiry.At.Equal(c.at.AddDate(0, 1, 0)) {
				t.Fatalf("周期额度跟着档位时段：%+v", b)
			}
		}
	}
}
