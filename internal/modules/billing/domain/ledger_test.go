package domain_test

import (
	"slices"
	"testing"
	"time"
	"uuid"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/events"
)

const day = 24 * time.Hour

func TestMonthCard_GrantsTierFeatureAndFirstPeriod(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(proMonthCard()), 5800)
	user := newUser()
	e.buy(user, l, 1)
	end := time.Date(2026, 2, 15, 10, 0, 0, 0, shanghai)

	es, err := e.svc.Entitlements(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 2 || es[0].Name != "export_pdf" || es[1].Name != "plan" || es[1].Level != 2 || !es[1].ValidUntil.Equal(end) {
		t.Fatalf("entitlements = %+v", es)
	}
	// 一个档位、一个功能开关各发一个事件；事件之间的先后不是契约。
	tierEvents := slices.DeleteFunc(slices.Clone(e.pub.Events), func(ev events.EntitlementChanged) bool { return ev.Type != events.EntitlementTier })
	if len(e.pub.Events) != 2 || len(tierEvents) != 1 || tierEvents[0].Level != 2 ||
		tierEvents[0].PreviousLevel != 0 || tierEvents[0].Version != 1 || tierEvents[0].Reason != events.ReasonPurchase {
		t.Fatalf("events = %+v", e.pub.Events)
	}
	b := e.balance(user, "credits")
	if b.Total != 5000 || b.ByKind[domain.BucketPeriod] != 5000 || !b.NextExpiry.At.Equal(end) {
		t.Fatalf("第一个额度周期立即发放，到月卡结束时到期：%+v", b)
	}
	// 到期：读接口按时段现算，定时任务补发事件。
	e.at(end)
	if lvl := e.tier(user, "plan"); lvl != 0 {
		t.Errorf("到期后档位 = %d", lvl)
	}
	n, err := e.svc.RefreshDueEntitlements(ctx)
	if err != nil || n != 2 {
		t.Fatalf("RefreshDueEntitlements = %d, %v", n, err)
	}
	last := e.pub.Events[len(e.pub.Events)-1]
	if last.Level != 0 || last.PreviousLevel != 2 || last.Version != 2 || last.Reason != events.ReasonExpired || last.ValidUntil != nil {
		t.Errorf("到期事件 = %+v", last)
	}
	if n, _ := e.svc.RefreshDueEntitlements(ctx); n != 0 {
		t.Errorf("处理过的快照不再到期：%d", n)
	}
	if b := e.balance(user, "credits"); b.Total != 0 {
		t.Errorf("月卡结束后额度到期：%+v", b)
	}
}

func TestMonthCard_SameLevelChains(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(proMonthCard()), 5800)
	user := newUser()
	e.buy(user, l, 1)
	e.advance(10 * day)
	e.buy(user, l, 1)
	end := time.Date(2026, 3, 15, 10, 0, 0, 0, shanghai)
	if len(e.pub.Events) != 2 {
		t.Errorf("同档位续买不改变有效级别，不发事件：%+v", e.pub.Events)
	}
	es, _ := e.svc.Entitlements(ctx, user)
	if es[1].Level != 2 || !es[1].ValidUntil.Equal(end) {
		t.Fatalf("第二张从第一张结束时开始，档位到 3 月 15 日：%+v", es)
	}
	if b := e.balance(user, "credits"); b.Total != 5000 {
		t.Fatalf("续买的月卡还没开始，不提前发额度：%+v", b)
	}
	// 续上的卡有自己的发放计划，2 月 15 日开始，由定时任务发放第一个周期。
	e.at(time.Date(2026, 2, 15, 10, 0, 0, 0, shanghai))
	if n, err := e.svc.IssueDueAllowances(ctx); err != nil || n != 1 {
		t.Fatalf("IssueDueAllowances = %d, %v", n, err)
	}
	b := e.balance(user, "credits")
	if b.Total != 5000 || !b.NextExpiry.At.Equal(end) {
		t.Fatalf("2 月 15 日发第二个周期：%+v", b)
	}
	if n, _ := e.svc.IssueDueAllowances(ctx); n != 0 {
		t.Errorf("同一周期不重复发：%d", n)
	}
	e.at(end)
	if n, _ := e.svc.IssueDueAllowances(ctx); n != 0 {
		t.Errorf("计划结束后不再发：%d", n)
	}
}

// 渠道不能补差价时，高档位的卡按普通购买，与当前档位并行（能补差价时是升级，见 upgrade_test.go）。
func TestMonthCard_DifferentLevelsRunInParallel(t *testing.T) {
	e := newEnv(t)
	e.pay.FixedAmount = true
	ctx := t.Context()
	pro := e.listing(e.product(proMonthCard()), 5800)
	maxCard := e.listing(e.product(maxMonthCard()), 9800)
	user := newUser()
	e.buy(user, pro, 2)
	e.advance(10 * day)
	e.buy(user, maxCard, 1)
	if lvl := e.tier(user, "plan"); lvl != 3 {
		t.Fatalf("不同档位并行，取最高：%d", lvl)
	}
	if b := e.balance(user, "credits"); b.Total != 25000 {
		t.Fatalf("两张卡的周期额度各自发放：%+v", b)
	}
	e.at(time.Date(2026, 2, 25, 10, 0, 0, 0, shanghai))
	if _, err := e.svc.RefreshDueEntitlements(ctx); err != nil {
		t.Fatal(err)
	}
	last := e.pub.Events[len(e.pub.Events)-1]
	if last.Type != events.EntitlementTier || last.Level != 2 || last.PreviousLevel != 3 || last.Reason != events.ReasonExpired {
		t.Fatalf("Max 到期后回到 Pro：%+v", last)
	}
	if lvl := e.tier(user, "plan"); lvl != 2 {
		t.Errorf("tier = %d", lvl)
	}
}

func TestYearCard_GrantsMonthlyOnAnchorDay(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(basicYearCard()), 29800)
	user := newUser()
	e.at(time.Date(2026, 1, 31, 9, 0, 0, 0, shanghai))
	e.buy(user, l, 1)
	for range 14 {
		e.clock = e.clock.AddDate(0, 0, 10)
		if _, err := e.svc.IssueDueAllowances(ctx); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			e.clock = e.clock.AddDate(0, 0, 10)
			if _, err := e.svc.IssueDueAllowances(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	var starts []string
	for _, b := range e.store.BucketsOf(user) {
		if b.Kind == domain.BucketPeriod {
			starts = append(starts, b.PeriodStart.In(shanghai).Format(time.DateOnly))
		}
	}
	want := []string{"2026-01-31", "2026-02-28", "2026-03-31", "2026-04-30", "2026-05-31", "2026-06-30", "2026-07-31", "2026-08-31", "2026-09-30", "2026-10-31", "2026-11-30", "2026-12-31"}
	if len(starts) != len(want) {
		t.Fatalf("一年发 12 次，锚点日按月末取最后一天：%v", starts)
	}
	for i := range want {
		if starts[i] != want[i] {
			t.Fatalf("第 %d 次 = %s, want %s（全部：%v）", i+1, starts[i], want[i], starts)
		}
	}
}

func TestAllowance_CatchesUpAfterDowntime(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(basicYearCard()), 29800)
	user := newUser()
	e.buy(user, l, 1)
	e.advance(95 * day)
	if n, err := e.svc.IssueDueAllowances(ctx); err != nil || n != 1 {
		t.Fatalf("IssueDueAllowances = %d, %v", n, err)
	}
	periods := 0
	for _, b := range e.store.BucketsOf(user) {
		if b.Kind == domain.BucketPeriod {
			periods++
		}
	}
	if periods != 4 {
		t.Errorf("停了三个月后一次补齐 3 个周期（加上首次共 4 个）：%d", periods)
	}
	if b := e.balance(user, "credits"); b.Total != 1000 {
		t.Errorf("补发的过期周期不计入当前余额：%+v", b)
	}
}

// 余额：周期额度 5000（2 月 15 日到期）、加油包 2000（30 天，2 月 14 日到期）、充值 300（永久）。
func ledgerEnv(t *testing.T) (*env, string) {
	e := newEnv(t)
	ctx := t.Context()
	e.grantKeys()
	if err := e.svc.CreateMeter(ctx, &domain.Meter{Code: "chat_tokens", Name: "对话", Unit: "token", QuotaKey: "credits", TierGroup: "plan"}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CreateRate(ctx, &domain.Rate{MeterCode: "chat_tokens", Credits: 1, PerUnits: 1}); err != nil {
		t.Fatal(err)
	}
	user := newUser()
	e.buy(user, e.listing(e.product(proMonthCard()), 5800), 1)
	e.buy(user, e.listing(e.product(addon2000()), 2500), 1)
	e.buy(user, e.listing(e.product(topup100()), 100), 3)
	return e, user
}

func (e *env) use(user string, amount int64, at time.Time) string {
	e.t.Helper()
	id := uuid.NewV7().String()
	if err := e.svc.RecordUsage(e.t.Context(), events.UsageRecorded{UsageID: id, UserID: user, Meter: "chat_tokens", Quantity: amount, OccurredAt: at}); err != nil {
		e.t.Fatalf("RecordUsage: %v", err)
	}
	return id
}

func TestRecordUsage_DeductionOrderDebtAndRepayment(t *testing.T) {
	e, user := ledgerEnv(t)
	ctx := t.Context()
	// 加油包先到期（2 月 14 日），所以先扣加油包，再扣周期额度，充值余额最后。
	e.use(user, 2500, e.clock)
	b := e.balance(user, "credits")
	if b.ByKind[domain.BucketAddon] != 0 || b.ByKind[domain.BucketPeriod] != 4500 || b.ByKind[domain.BucketTopup] != 300 {
		t.Fatalf("先到期先扣：%+v", b.ByKind)
	}
	id := e.use(user, 4700, e.clock)
	// 重复投递只扣一次。
	if err := e.svc.RecordUsage(ctx, events.UsageRecorded{UsageID: id, UserID: user, Meter: "chat_tokens", Quantity: 4700, OccurredAt: e.clock}); err != nil {
		t.Fatal(err)
	}
	b = e.balance(user, "credits")
	if b.ByKind[domain.BucketPeriod] != 0 || b.ByKind[domain.BucketTopup] != 100 || b.Debt != 0 {
		t.Fatalf("周期额度用完再动充值：%+v", b)
	}
	over := e.use(user, 600, e.clock)
	b = e.balance(user, "credits")
	if b.Total != 0 || b.Debt != 500 {
		t.Fatalf("不够扣的记为欠额：%+v", b)
	}
	if avail, _ := e.svc.Available(ctx, user, "credits"); avail != 0 {
		t.Errorf("有欠额时可用额度不为正：%d", avail)
	}
	usages, _, err := e.svc.Usages(ctx, user, "", 10)
	if err != nil || len(usages) != 3 || usages[0].UsageID != over || usages[0].Overdraft != 500 || usages[0].Amount != 600 {
		t.Fatalf("usages = %+v %v", usages, err)
	}
	// 新的一笔额度入账时先抵扣欠额，并记一条 allocation 关联原用量。
	e.buy(user, e.mustListing(e.findProduct("topup_credits")), 10)
	b = e.balance(user, "credits")
	if b.Debt != 0 || b.ByKind[domain.BucketTopup] != 500 {
		t.Fatalf("充值 1000 先还 500 欠额：%+v", b)
	}
	repaid := int64(0)
	for _, a := range e.store.Allocations() {
		if a.UsageID == over {
			repaid += a.Amount
		}
	}
	if repaid != 600 {
		t.Errorf("透支的那笔用量 = 100（充值余额）+ 500（抵扣），实际 %d", repaid)
	}
}

func (e *env) findProduct(code string) *domain.Product {
	e.t.Helper()
	r, err := e.svc.ListProducts(e.t.Context(), domain.ProductFilter{Keyword: code}, pageSortCreated, firstPage(e.t))
	if err != nil || len(r.Items) == 0 {
		e.t.Fatalf("product %s: %v", code, err)
	}
	return r.Items[0]
}

func TestRecordUsage_UsesBucketsAvailableWhenUsageOccurred(t *testing.T) {
	e, user := ledgerEnv(t)
	occurred := time.Date(2026, 2, 15, 9, 59, 0, 0, shanghai)
	// 周期额度 10:00 到期；9:59 的用量在 10:01 才处理，仍然从周期额度里扣。
	e.at(occurred.Add(2 * time.Minute))
	e.use(user, 100, occurred)
	for _, bkt := range e.store.BucketsOf(user) {
		if bkt.Kind == domain.BucketPeriod && bkt.Remaining != 4900 {
			t.Fatalf("从用量发生时可用的周期额度扣：%+v", bkt)
		}
	}
	// 同样晚到的用量，发生在到期之后，就只能扣充值余额（加油包 2 月 14 日已到期）。
	e.use(user, 100, occurred.Add(2*time.Minute))
	if b := e.balance(user, "credits"); b.ByKind[domain.BucketTopup] != 200 {
		t.Fatalf("到期后发生的用量不能扣已到期的桶：%+v", b)
	}
}

func TestRecordUsage_RateByTierAtOccurredAt(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.grantKeys()
	if err := e.svc.CreateMeter(ctx, &domain.Meter{Code: "chat_tokens", Name: "对话", Unit: "token", QuotaKey: "credits", TierGroup: "plan"}); err != nil {
		t.Fatal(err)
	}
	two := 2
	since := e.clock.Add(-day)
	for _, r := range []domain.Rate{
		{MeterCode: "chat_tokens", Credits: 3, PerUnits: 1000, EffectiveFrom: since},
		{MeterCode: "chat_tokens", TierLevel: &two, Credits: 2, PerUnits: 1000, EffectiveFrom: since},
		{MeterCode: "chat_tokens", Credits: 5, PerUnits: 1000, EffectiveFrom: e.clock.Add(30 * day)},
	} {
		if err := e.svc.CreateRate(ctx, &r); err != nil {
			t.Fatal(err)
		}
	}
	user := newUser()
	e.buy(user, e.listing(e.product(proMonthCard()), 5800), 1)
	if q, err := e.svc.Quote(ctx, user, "chat_tokens", 1500); err != nil || q != 3 {
		t.Fatalf("Pro 用专属费率：⌈1500 × 2 / 1000⌉ = 3，got %d %v", q, err)
	}
	before := e.clock.Add(-time.Hour)
	e.use(user, 1500, before)
	usages, _, _ := e.svc.Usages(ctx, user, "", 10)
	if usages[0].Amount != 5 {
		t.Fatalf("用量发生在买月卡之前，用通用费率：⌈1500 × 3 / 1000⌉ = 5，got %d", usages[0].Amount)
	}
	if usages[0].Overdraft != 5 {
		t.Errorf("买月卡之前没有可用的桶，全部记为欠额：%+v", usages[0])
	}
	e.advance(40 * day)
	other := newUser()
	if q, _ := e.svc.Quote(ctx, other, "chat_tokens", 1); q != 1 {
		t.Errorf("调价后的通用费率，不足 1 点向上取整：%d", q)
	}
}

func TestRecordUsage_UnknownMeterIsRetried(t *testing.T) {
	e := newEnv(t)
	err := e.svc.RecordUsage(t.Context(), events.UsageRecorded{UsageID: uuid.NewV7().String(), UserID: newUser(), Meter: "nope", Quantity: 1, OccurredAt: e.clock})
	wantIs(t, err, domain.ErrUnpriceable)
	// 不合法的事件重试也不会变好，记录后丢弃。
	if err := e.svc.RecordUsage(t.Context(), events.UsageRecorded{UsageID: "x", UserID: newUser(), Meter: "nope", Quantity: 1, OccurredAt: e.clock}); err != nil {
		t.Errorf("不合法的事件 = %v, want nil", err)
	}
}

func TestOneTimeFeatures(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	e.buy(user, e.listing(e.product(templatesPack()), 1200), 1)
	e.advance(3650 * day)
	es, err := e.svc.Entitlements(t.Context(), user)
	if err != nil || len(es) != 1 || es[0].Name != "premium_templates" || es[0].ValidUntil != nil {
		t.Fatalf("买断的功能永久有效：%+v %v", es, err)
	}
}

func TestSweepDeletedUsers(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(proMonthCard()), 5800)
	alive, gone := newUser(), newUser()
	e.buy(alive, l, 1)
	e.buy(gone, l, 1)
	e.users.Live[alive] = true
	n, err := e.svc.SweepDeletedUsers(ctx)
	if err != nil || n != 1 {
		t.Fatalf("SweepDeletedUsers = %d, %v", n, err)
	}
	if e.tier(gone, "plan") != 0 || e.balance(gone, "credits").Total != 0 {
		t.Error("已注销用户的权益和额度被删除")
	}
	if e.tier(alive, "plan") != 2 || e.balance(alive, "credits").Total != 5000 {
		t.Error("仍然存在的用户不受影响")
	}
	if os, _, _ := e.svc.Orders(ctx, gone, "", 10); len(os) != 1 {
		t.Error("订单是财务记录，保留")
	}
}

// 1 月 31 日买的月卡到 2 月 28 日；续上的卡从 2 月 28 日开始，按它自己的锚点发放，中间每一刻都有周期额度。
func TestMonthCard_ChainedCardsLeaveNoGap(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(proMonthCard()), 5800)
	user := newUser()
	e.at(time.Date(2026, 1, 31, 9, 0, 0, 0, shanghai))
	e.buy(user, l, 1)
	e.buy(user, l, 2)
	end := time.Date(2026, 4, 28, 9, 0, 0, 0, shanghai)
	for e.clock.Before(end) {
		if _, err := e.svc.IssueDueAllowances(ctx); err != nil {
			t.Fatal(err)
		}
		if b := e.balance(user, "credits"); b.ByKind[domain.BucketPeriod] != 5000 {
			t.Fatalf("%s 周期额度 = %d，续卡之间不能有空档", e.clock.Format(time.DateTime), b.ByKind[domain.BucketPeriod])
		}
		e.advance(6 * time.Hour)
	}
	if b := e.balance(user, "credits"); b.Total != 0 {
		t.Errorf("最后一张卡结束后没有周期额度：%+v", b)
	}
}

// 一个出错的发放计划记日志后跳过，不挡住排在后面的计划，错误最后汇总返回。
func TestIssueDueAllowances_SkipsFailingAllowance(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	user := newUser()
	broken := &domain.Allowance{ID: uuid.NewV7().String(), UserID: user, Key: "credits", Amount: 1, Per: "bad",
		SourceType: domain.SourceOrder, SourceID: uuid.NewV7().String(), AnchorAt: e.clock.Add(-time.Hour), NextAt: e.clock.Add(-time.Hour), EndsAt: e.clock.Add(time.Hour)}
	ok := &domain.Allowance{ID: uuid.NewV7().String(), UserID: user, Key: "credits", Amount: 7, Per: "P1M",
		SourceType: domain.SourceOrder, SourceID: uuid.NewV7().String(), AnchorAt: e.clock, NextAt: e.clock, EndsAt: e.clock.AddDate(0, 1, 0)}
	for _, a := range []*domain.Allowance{broken, ok} {
		if err := e.store.CreateAllowance(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	n, err := e.svc.IssueDueAllowances(ctx)
	if err == nil || n != 1 {
		t.Fatalf("IssueDueAllowances = %d, %v；want 1 个成功、汇总返回错误", n, err)
	}
	if b := e.balance(user, "credits"); b.Total != 7 {
		t.Fatalf("排在出错计划后面的计划照常发放：%+v", b)
	}
}

func TestMeter_TierRateRequiresTierGroup(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.grantKeys()
	if err := e.svc.CreateMeter(ctx, &domain.Meter{Code: "images", Name: "图片", Unit: "张", QuotaKey: "credits"}); err != nil {
		t.Fatal(err)
	}
	two := 2
	if err := e.svc.CreateRate(ctx, &domain.Rate{MeterCode: "images", TierLevel: &two, Credits: 1, PerUnits: 1}); err == nil {
		t.Fatal("没有档位组的计量项不能加专属费率：这条费率永远不会被选中")
	}
	if err := e.svc.CreateRate(ctx, &domain.Rate{MeterCode: "images", Credits: 1, PerUnits: 1}); err != nil {
		t.Fatalf("通用费率照常添加：%v", err)
	}
}
