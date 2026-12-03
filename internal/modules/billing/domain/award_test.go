package domain_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/events"
)

func (e *env) award(user string, p *domain.Product, qty int64) *domain.Award {
	e.t.Helper()
	e.users.Live[user] = true
	a, err := e.svc.GrantAward(e.t.Context(), domain.AwardInput{
		UserID: user, ProductID: p.ID, Quantity: qty, Source: domain.AwardCompensation, StaffID: newUser(), Reason: "故障补偿",
	})
	if err != nil {
		e.t.Fatalf("GrantAward: %v", err)
	}
	return a
}

func (e *env) revoke(a *domain.Award) {
	e.t.Helper()
	if err := e.svc.RevokeAward(e.t.Context(), a.ID, newUser(), "发错了"); err != nil {
		e.t.Fatalf("RevokeAward: %v", err)
	}
}

// 授予和买一样发放：时长接在同档位已有的卡后面，周期额度按卡发，事件原因是 award。
func TestAward_ChainsLikePurchase(t *testing.T) {
	e := newEnv(t)
	p := e.product(proMonthCard())
	user := newUser()
	e.buy(user, e.listing(p, 5800), 1)
	e.award(user, p, 1)
	if lvl, until := e.tier(user, "plan"), e.planUntil(user); lvl != 2 || !until.Equal(date(3, 15)) {
		t.Fatalf("补偿的一个月接在付费卡后面：%d %s", lvl, until)
	}
	e.at(date(2, 15))
	if n, err := e.svc.IssueDueAllowances(t.Context()); err != nil || n != 1 {
		t.Fatalf("2 月 15 日授予的卡开始发周期额度：%d %v", n, err)
	}
	if b := e.balance(user, "credits"); b.ByKind[domain.BucketPeriod] != 5000 {
		t.Fatalf("%+v", b)
	}
}

// 收回授予：已经开始的截到现在，排在它后面的付费卡前移补上；用掉的额度不追扣。
func TestAward_RevokeMovesLaterCardsForward(t *testing.T) {
	e := newEnv(t)
	p := e.product(proMonthCard())
	user := newUser()
	a := e.award(user, p, 1)
	e.buy(user, e.listing(p, 5800), 1)
	e.advance(10 * day)
	events0 := len(e.pub.Events)
	e.revoke(a)
	if lvl, until := e.tier(user, "plan"), e.planUntil(user); lvl != 2 || !until.Equal(date(2, 25)) {
		t.Fatalf("付费卡从现在开始：%d %s", lvl, until)
	}
	if len(e.pub.Events) != events0 {
		t.Errorf("一直是 Pro，不发事件：%+v", e.pub.Events[events0:])
	}
	if b := e.balance(user, "credits"); b.Total != 5000 || !b.NextExpiry.At.Equal(date(2, 25)) {
		t.Fatalf("授予的周期额度作废，付费卡立即发第一个周期：%+v", b)
	}
	got, err := e.svc.Awards(t.Context(), user, firstPage(t))
	if err != nil || len(got.Items) != 1 || got.Items[0].RevokedAt == nil || got.Items[0].RevokeReason != "发错了" {
		t.Fatalf("记下收回：%+v %v", got, err)
	}
	logs, err := e.svc.ReclaimLogsBySource(t.Context(), domain.SourceAward, a.ID)
	if err != nil || len(logs) != 1 || logs[0].CauseType != "award_revoke" || len(logs[0].Items) == 0 {
		t.Fatalf("收回授予留下记录：%+v %v", logs, err)
	}
	e.revoke(a) // 重复收回什么也不做
}

// 退掉付费卡时，排在后面的授予前移。
func TestAward_MovesForwardWhenCardRefunded(t *testing.T) {
	e := newEnv(t)
	p := e.product(proMonthCard())
	user := newUser()
	o := e.buy(user, e.listing(p, 5800), 1)
	e.award(user, p, 1)
	e.advance(10 * day)
	e.refund(o, o.AmountCents, 0)
	if lvl, until := e.tier(user, "plan"), e.planUntil(user); lvl != 2 || !until.Equal(date(2, 25)) {
		t.Fatalf("授予的一个月从现在开始：%d %s", lvl, until)
	}
	if b := e.balance(user, "credits"); b.Total != 5000 {
		t.Fatalf("授予的卡立即发第一个周期：%+v", b)
	}
}

// 授予的一次性额度是 award 种类（不算花钱买的，扣减排在加油包之后）；收回时作废剩余，不形成欠额；收回档位时发布 revoked。
func TestAward_OneTimeQuotaAndRevokedEvent(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.grantKeys()
	if err := e.svc.CreateMeter(ctx, &domain.Meter{Code: "chat_tokens", Name: "对话", Unit: "token", QuotaKey: "credits"}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CreateRate(ctx, &domain.Rate{MeterCode: "chat_tokens", Credits: 1, PerUnits: 1}); err != nil {
		t.Fatal(err)
	}
	addon := addon2000()
	addon.PurchaseRequires = nil
	user := newUser()
	a := e.award(user, e.product(addon), 2)
	if b := e.balance(user, "credits"); b.ByKind[domain.BucketAward] != 4000 || b.ByKind[domain.BucketAddon] != 0 {
		t.Fatalf("授予的额度：%+v", b)
	}
	e.use(user, 1000, e.clock)
	e.revoke(a)
	if b := e.balance(user, "credits"); b.Total != 0 || b.Debt != 0 {
		t.Fatalf("剩余作废，用掉的不追扣：%+v", b)
	}

	card := e.award(user, e.product(proMonthCard()), 1)
	e.revoke(card)
	var reasons []string
	for _, x := range e.pub.Events {
		if x.Type == domain.EntitlementTier {
			reasons = append(reasons, x.Reason)
		}
	}
	if !slices.Equal(reasons, []string{events.ReasonAward, events.ReasonRevoked}) {
		t.Fatalf("档位事件的原因：%v", reasons)
	}
}

func TestAward_Validation(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	user := newUser()
	draft := proMonthCard()
	draft.Status = domain.ProductDraft
	if err := e.svc.CreateProduct(ctx, &draft); err != nil {
		t.Fatal(err)
	}
	p := e.product(maxMonthCard())
	in := domain.AwardInput{UserID: user, ProductID: p.ID, Source: domain.AwardAdmin}
	if _, err := e.svc.GrantAward(ctx, in); err != domain.ErrUserNotFound {
		t.Fatalf("用户不存在：%v", err)
	}
	e.users.Live[user] = true
	in.ProductID = draft.ID
	wantIs(t, func() error { _, err := e.svc.GrantAward(ctx, in); return err }(), domain.ErrAwardProductInvalid)
	in.ProductID, in.Quantity = p.ID, 101
	wantIs(t, func() error { _, err := e.svc.GrantAward(ctx, in); return err }(), domain.ErrQuantityInvalid)
}

// 授予的时长不参与升级补差价：只升付费的卡，授予的那段保持原档位，排在升级之后照常生效。
func TestAward_NotUpgraded(t *testing.T) {
	e, user, pro, maxCard, _ := upgradeEnv(t)
	proProduct, err := e.svc.GetProduct(t.Context(), pro.ProductID)
	if err != nil {
		t.Fatal(err)
	}
	e.award(user, proProduct, 1)
	item := e.offerFor(user, maxCard)
	if quote := item.Upgrades[maxCard.ID]["CNY"]; quote != 2710 {
		t.Fatalf("只按付费的那张卡算差价：%d", quote)
	}
	e.buy(user, maxCard, 1)
	e.at(date(2, 16))
	if _, err := e.svc.RefreshDueEntitlements(t.Context()); err != nil {
		t.Fatal(err)
	}
	if lvl, until := e.tier(user, "plan"), e.planUntil(user); lvl != 2 || !until.Equal(date(3, 15)) {
		t.Fatalf("付费卡结束后是授予的 Pro：%d %s", lvl, until)
	}
}

func trialPro(rules ...string) domain.Product {
	p := proMonthCard()
	p.Trial = &domain.Trial{Duration: "P7D", Rules: rules}
	return p
}

// 免费试用：按商品的 grants 发放 7 天，同一档位组只能试用一次；商品列表据此标出能不能试用。
func TestTrial_OncePerGroup(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(trialPro())
	l := e.listing(p, 5800)
	user := newUser()
	if !e.offerFor(user, l).TrialAvailable {
		t.Fatal("没试用过的用户可以试用")
	}
	if _, err := e.svc.StartTrial(ctx, user, p.Code, webClient); err != nil {
		t.Fatal(err)
	}
	if lvl, until := e.tier(user, "plan"), e.planUntil(user); lvl != 2 || !until.Equal(e.clock.AddDate(0, 0, 7)) {
		t.Fatalf("试用 7 天：%d %s", lvl, until)
	}
	if b := e.balance(user, "credits"); b.Total != 5000 || !b.NextExpiry.At.Equal(e.clock.AddDate(0, 0, 7)) {
		t.Fatalf("周期额度到试用结束为止：%+v", b)
	}
	if e.offerFor(user, l).TrialAvailable {
		t.Fatal("试用过就不再显示")
	}
	e.advance(8 * day)
	_, err := e.svc.StartTrial(ctx, user, p.Code, webClient)
	wantIs(t, err, domain.ErrTrialUsed)
}

// 资格是业务策略：商品引用登记过的规则，规则不通过不能试用；当前档位已经不低于试用的档位时也不能试用（会被盖住）。
func TestTrial_EligibilityRules(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	newcomers := map[string]bool{}
	e.svc.AddEligibilityRule("new_user", func(_ context.Context, q domain.EligibilityQuery) (bool, error) {
		return newcomers[q.UserID], nil
	})
	bad := trialPro("unknown_rule")
	bad.Status = domain.ProductActive
	wantCode(t, e.svc.CreateProduct(ctx, &bad), "billing_product_invalid")

	p := e.product(trialPro("new_user"))
	l := e.listing(p, 5800)
	oldUser, newbie := newUser(), newUser()
	newcomers[newbie] = true
	_, err := e.svc.StartTrial(ctx, oldUser, p.Code, webClient)
	wantIs(t, err, domain.ErrTrialUnavailable)
	if e.offerFor(oldUser, l).TrialAvailable || !e.offerFor(newbie, l).TrialAvailable {
		t.Fatal("商品列表按规则标出")
	}

	maxCard := e.listing(e.product(maxMonthCard()), 9800)
	e.pay.FixedAmount = true
	e.buy(newbie, maxCard, 1)
	_, err = e.svc.StartTrial(ctx, newbie, p.Code, webClient)
	wantIs(t, err, domain.ErrTrialUnavailable)
}

func TestAward_StaffIdempotency(t *testing.T) {
	e := newEnv(t)
	p := e.product(topup100())
	in := domain.AwardInput{UserID: newUser(), ProductID: p.ID, Quantity: 1, Source: domain.AwardAdmin, StaffID: newUser(), Reason: "活动补偿", IdempotencyKey: "grant-1"}
	e.users.Live[in.UserID] = true
	first, err := e.svc.GrantAward(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.svc.GrantAward(t.Context(), in)
	if err != nil || again.ID != first.ID || e.balance(in.UserID, "credits").Total != 100 {
		t.Fatalf("重放返回同一授予且不重复发放：%+v %+v %v", first, again, err)
	}
	in.Reason = "不同内容"
	if _, err := e.svc.GrantAward(t.Context(), in); !errors.Is(err, domain.ErrIdempotencyKeyReused) {
		t.Fatalf("同 Key 换内容 = %v", err)
	}
}
