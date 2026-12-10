package domain_test

import (
	"context"
	"fmt"
	"testing"

	"app.local/internal/kit/errs"
	"app.local/internal/kit/uow"
	"app.local/internal/modules/billing/domain"
)

// trial 建一份启用的免费试用，内容是 p。
func (e *env) trial(p *domain.Product, duration string, rules ...string) *domain.Trial {
	e.t.Helper()
	t := &domain.Trial{ProductID: p.ID, Duration: duration, Status: domain.TrialActive, Conditions: domain.Conditions{Rules: rules}}
	if err := e.svc.CreateTrial(e.t.Context(), t); err != nil {
		e.t.Fatalf("CreateTrial: %v", err)
	}
	return t
}

// trialGroups 是用户现在能领的试用的档位组。
func (e *env) trialGroups(user string) []string {
	e.t.Helper()
	offers, err := e.svc.AvailableTrials(e.t.Context(), user, webClient)
	if err != nil {
		e.t.Fatal(err)
	}
	out := []string{}
	for _, o := range offers {
		out = append(out, o.Trial.TierGroup)
	}
	return out
}

// 免费试用属于档位组：按内容商品的 grants 发放试用时长；同一档位组每人只能领一次，换了内容商品也一样。内容商品不需要上架项。
func TestTrial_OncePerGroupAcrossProducts(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	pro := e.product(proMonthCard())
	maxCard := e.product(maxMonthCard())
	tr := e.trial(pro, "P3D")
	user := newUser()

	offers, err := e.svc.AvailableTrials(ctx, user, webClient)
	if err != nil || len(offers) != 1 || offers[0].Trial.ID != tr.ID || offers[0].Product.ID != pro.ID || offers[0].Level != 2 {
		t.Fatalf("没有上架项的商品也能作为试用内容列出：%+v %v", offers, err)
	}
	a, err := e.svc.StartTrial(ctx, user, "plan", webClient)
	if err != nil {
		t.Fatal(err)
	}
	if a.Source != domain.AwardTrial || a.SourceRef != tr.ID || a.ProductID != pro.ID || a.Duration != "P3D" || a.TierGroup != "plan" {
		t.Fatalf("授予记下试用 ID、内容商品和时长：%+v", a)
	}
	if lvl, until := e.tier(user, "plan"), e.planUntil(user); lvl != 2 || !until.Equal(e.clock.AddDate(0, 0, 3)) {
		t.Fatalf("试用 3 天：%d %s", lvl, until)
	}
	if b := e.balance(user, "credits"); b.Total != 5000 || !b.NextExpiry.At.Equal(e.clock.AddDate(0, 0, 3)) {
		t.Fatalf("周期额度与买一份内容商品相同，到试用结束为止：%+v", b)
	}
	if got := e.trialGroups(user); len(got) != 0 {
		t.Fatalf("领过就不再列出：%v", got)
	}

	tr.ProductID = maxCard.ID
	if err := e.svc.UpdateTrial(ctx, tr); err != nil {
		t.Fatal(err)
	}
	e.advance(4 * day)
	_, err = e.svc.StartTrial(ctx, user, "plan", webClient)
	wantIs(t, err, domain.ErrTrialUsed)
	if got := e.trialGroups(user); len(got) != 0 {
		t.Fatalf("换了内容商品，同一档位组仍只能领一次：%v", got)
	}
	claims, err := e.svc.TrialClaims(ctx, []string{tr.ID})
	if err != nil || claims[tr.ID] != 1 {
		t.Fatalf("领取人数：%v %v", claims, err)
	}
}

// 归档只停止售卖：内容商品归档后试用照常列出、可以领取，商品列表里不再出现。
func TestTrial_ArchivedContentStillWorks(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	card := e.product(proMonthCard())
	l := e.listing(card, 5800)
	e.trial(card, "P3D")
	card.Status = domain.ProductArchived
	if err := e.svc.UpdateProduct(ctx, card); err != nil {
		t.Fatal(err)
	}
	user := newUser()
	cat, err := e.svc.Catalog(ctx, user, webClient)
	if err != nil || len(cat.Groups) != 0 {
		t.Fatalf("归档商品不再出售：%+v %v", cat, err)
	}
	if got := e.trialGroups(user); len(got) != 1 {
		t.Fatalf("归档不影响试用：%v", got)
	}
	if _, err := e.svc.StartTrial(ctx, user, "plan", webClient); err != nil {
		t.Fatalf("归档商品作为试用内容仍可领取：%v", err)
	}
	if _, err := e.svc.CreateOrder(ctx, newUser(), domain.CreateOrderInput{ListingID: l.ID, Quantity: 1, IdempotencyKey: "k", Client: webClient}); err == nil {
		t.Fatal("归档商品不能下单")
	}

	other := maxMonthCard()
	other.Status = domain.ProductArchived
	if err := e.svc.CreateProduct(ctx, &other); err != nil {
		t.Fatal(err)
	}
	tr := &domain.Trial{ProductID: other.ID, Duration: "P1D", Status: domain.TrialInactive}
	if err := e.svc.CreateTrial(ctx, tr); err != nil {
		t.Fatalf("已归档的商品也能作为试用内容：%v", err)
	}
}

// 列出能领 ⇔ 领取通过：同一组情况分别看 AvailableTrials 和 StartTrial。
func TestTrial_ListMatchesStart(t *testing.T) {
	newcomers := map[string]bool{}
	setup := func(t *testing.T) (*env, *domain.Trial) {
		e := newEnv(t)
		e.svc.AddEligibilityRule(domain.Definition{Name: "new_user", Title: "注册 7 天内的新用户"}, func(_ context.Context, q domain.EligibilityQuery) (bool, error) {
			if q.TrialID == "" {
				return false, fmt.Errorf("判断试用时带上试用 ID：%+v", q)
			}
			return newcomers[q.UserID], nil
		})
		return e, e.trial(e.product(proMonthCard()), "P3D", "new_user")
	}
	for _, c := range []struct {
		name    string
		prepare func(e *env, tr *domain.Trial, user string)
		want    error
	}{
		{"能领", func(*env, *domain.Trial, string) {}, nil},
		{"不满足规则", func(_ *env, _ *domain.Trial, user string) { delete(newcomers, user) }, domain.ErrTrialUnavailable},
		{"当前级别更高", func(e *env, _ *domain.Trial, user string) {
			e.buy(user, e.listing(e.product(maxMonthCard()), 9800), 1)
		}, domain.ErrTrialUnavailable},
		{"当前级别相同", func(e *env, tr *domain.Trial, user string) {
			p, err := e.svc.GetProduct(e.t.Context(), tr.ProductID)
			if err != nil {
				e.t.Fatal(err)
			}
			e.buy(user, e.listing(p, 5800), 1)
		}, domain.ErrTrialUnavailable},
		{"已领过", func(e *env, _ *domain.Trial, user string) {
			if _, err := e.svc.StartTrial(e.t.Context(), user, "plan", webClient); err != nil {
				e.t.Fatal(err)
			}
			e.advance(4 * day)
		}, domain.ErrTrialUsed},
		{"试用停用", func(e *env, tr *domain.Trial, _ string) {
			tr.Status = domain.TrialInactive
			if err := e.svc.UpdateTrial(e.t.Context(), tr); err != nil {
				e.t.Fatal(err)
			}
		}, domain.ErrTrialUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, tr := setup(t)
			user := newUser()
			newcomers[user] = true
			c.prepare(e, tr, user)
			listed := len(e.trialGroups(user)) == 1
			_, err := e.svc.StartTrial(t.Context(), user, "plan", webClient)
			wantIs(t, err, c.want)
			if listed != (c.want == nil) {
				t.Fatalf("列出 = %v，领取 = %v", listed, err)
			}
		})
	}
	t.Run("没有这个档位组的试用", func(t *testing.T) {
		e := newEnv(t)
		user := newUser()
		if got := e.trialGroups(user); len(got) != 0 {
			t.Fatalf("%v", got)
		}
		_, err := e.svc.StartTrial(t.Context(), user, "plan", webClient)
		wantIs(t, err, domain.ErrTrialUnavailable)
	})
}

// 停用后不能再领，已领取的不受影响。
func TestTrial_DisableKeepsClaimed(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	tr := e.trial(e.product(proMonthCard()), "P3D")
	early := newUser()
	if _, err := e.svc.StartTrial(ctx, early, "plan", webClient); err != nil {
		t.Fatal(err)
	}
	tr.Status = domain.TrialInactive
	if err := e.svc.UpdateTrial(ctx, tr); err != nil {
		t.Fatal(err)
	}
	if e.tier(early, "plan") != 2 {
		t.Fatal("已领取的照常有效")
	}
	_, err := e.svc.StartTrial(ctx, newUser(), "plan", webClient)
	wantIs(t, err, domain.ErrTrialUnavailable)
}

// 保存试用时校验：内容商品存在、是订阅或月卡、不是草稿；换内容只能换同一档位组的；每个档位组最多一份启用的；乐观锁。
func TestTrial_Validation(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	card := e.product(proMonthCard())
	draft := maxMonthCard()
	draft.Status = domain.ProductDraft
	if err := e.svc.CreateProduct(ctx, &draft); err != nil {
		t.Fatal(err)
	}
	topup := e.product(topup100())
	team := maxMonthCard()
	team.Code, team.Grants[0].Group = "team_card", "team"
	teamCard := e.product(team)

	for name, tr := range map[string]domain.Trial{
		"商品不存在":    {ProductID: newUser(), Duration: "P3D", Status: domain.TrialActive},
		"商品 ID 非法": {ProductID: "x", Duration: "P3D", Status: domain.TrialActive},
		"草稿商品":     {ProductID: draft.ID, Duration: "P3D", Status: domain.TrialActive},
		"不是订阅或月卡":  {ProductID: topup.ID, Duration: "P3D", Status: domain.TrialActive},
		"时长不合法":    {ProductID: card.ID, Duration: "3 天", Status: domain.TrialActive},
		"状态不合法":    {ProductID: card.ID, Duration: "P3D", Status: "on"},
		"规则没登记":    {ProductID: card.ID, Duration: "P3D", Status: domain.TrialActive, Conditions: domain.Conditions{Rules: []string{"nope"}}},
	} {
		if ae, ok := errs.As(e.svc.CreateTrial(ctx, &tr)); !ok || ae.Code != "billing_trial_invalid" {
			t.Errorf("%s：%v", name, ae)
		}
	}

	tr := e.trial(card, "P3D")
	if tr.TierGroup != "plan" || tr.Version != 1 {
		t.Fatalf("档位组由内容商品推出：%+v", tr)
	}
	second := domain.Trial{ProductID: card.ID, Duration: "P1D", Status: domain.TrialActive}
	wantIs(t, e.svc.CreateTrial(ctx, &second), domain.ErrTrialGroupTaken)
	second.Status = domain.TrialInactive
	if err := e.svc.CreateTrial(ctx, &second); err != nil {
		t.Fatalf("停用的不占档位组：%v", err)
	}
	if teamTrial := e.trial(teamCard, "P1D"); teamTrial.TierGroup != "team" {
		t.Fatalf("别的档位组各有一份：%+v", teamTrial)
	}

	moved := *tr
	moved.ProductID = teamCard.ID
	wantCode(t, e.svc.UpdateTrial(ctx, &moved), "billing_trial_invalid")
	stale := *tr
	if err := e.svc.UpdateTrial(ctx, tr); err != nil {
		t.Fatal(err)
	}
	wantIs(t, e.svc.UpdateTrial(ctx, &stale), domain.ErrTrialConflict)
}

// 试用表单选内容商品：按档位组、类型、状态先筛再取最新的 20 个，较早创建的合法商品不会被后建的其它商品挤掉。
func TestProductOptions_FilterBeforeLimit(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	card := e.product(proMonthCard())
	for i := range 25 {
		p := topup100()
		p.Code = fmt.Sprintf("topup_%d", i)
		e.product(p)
	}
	f := domain.ProductFilter{TierGroup: "plan", Kind: []domain.ProductKind{domain.ProductSubscription, domain.ProductNonRenewing},
		Status: []domain.ProductStatus{domain.ProductActive, domain.ProductArchived}}
	got, err := e.svc.ProductOptions(ctx, f, nil)
	if err != nil || len(got) != 1 || got[0].ID != card.ID {
		t.Fatalf("先筛再取：%v %v", got, err)
	}
	all, err := e.svc.ProductOptions(ctx, domain.ProductFilter{}, nil)
	if err != nil || len(all) != 20 {
		t.Fatalf("不筛时最多 20 个：%d %v", len(all), err)
	}
}

// 资格规则是业务回调，可能读别的模块：领取试用时在开事务之前判断，规则拿到的 ctx 不在 billing 的事务里。
func TestTrial_RulesRunOutsideTransaction(t *testing.T) {
	e := newEnv(t)
	var calls, inTx int
	e.svc.AddEligibilityRule(domain.Definition{Name: "new_user", Title: "新用户"}, func(ctx context.Context, _ domain.EligibilityQuery) (bool, error) {
		calls++
		if uow.InTransaction(ctx) {
			inTx++
		}
		return true, nil
	})
	e.trial(e.product(proMonthCard()), "P3D", "new_user")
	if _, err := e.svc.StartTrial(t.Context(), newUser(), "plan", webClient); err != nil {
		t.Fatal(err)
	}
	if calls == 0 || inTx != 0 {
		t.Fatalf("规则调用 %d 次，其中在事务里 %d 次", calls, inTx)
	}
}

// 判断条件之后、锁住试用之前，后台改了试用：按锁住的新版本重新判断条件，不按旧版本的判断结果发放。
func TestTrial_ChangedAfterRulesRechecked(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	var tr *domain.Trial
	e.svc.AddEligibilityRule(domain.Definition{Name: "new_user", Title: "新用户"}, func(ctx context.Context, _ domain.EligibilityQuery) (bool, error) {
		if len(tr.Conditions.Rules) == 1 {
			tr.Conditions.Rules = []string{"new_user", "never_paid"}
			if err := e.svc.UpdateTrial(ctx, tr); err != nil {
				return false, err
			}
		}
		return true, nil
	})
	e.svc.AddEligibilityRule(domain.Definition{Name: "never_paid", Title: "没付过款"}, func(context.Context, domain.EligibilityQuery) (bool, error) {
		return false, nil
	})
	tr = e.trial(e.product(proMonthCard()), "P3D", "new_user")
	_, err := e.svc.StartTrial(ctx, newUser(), "plan", webClient)
	wantIs(t, err, domain.ErrTrialUnavailable)
	claims, err := e.svc.TrialClaims(ctx, []string{tr.ID})
	if err != nil || claims[tr.ID] != 0 {
		t.Fatalf("没有发放：%v %v", claims, err)
	}
}
