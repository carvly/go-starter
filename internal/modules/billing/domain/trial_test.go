package domain_test

import (
	"context"
	"testing"

	"app.local/internal/kit/errs"
	"app.local/internal/kit/uow"
	"app.local/internal/modules/billing/domain"
)

// trial 保存一份启用的免费试用设置：level 级、duration。
func (e *env) trial(level int, duration string, rules ...string) *domain.Trial {
	e.t.Helper()
	cur, err := e.svc.GetTrial(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	t := &domain.Trial{Enabled: true, Level: level, Duration: duration, Conditions: domain.Conditions{Rules: rules}, Version: cur.Version}
	if err := e.svc.SaveTrial(e.t.Context(), t); err != nil {
		e.t.Fatalf("SaveTrial: %v", err)
	}
	return t
}

// trialOffered 报告用户现在能领免费试用（AvailableTrial），不能时返回原因。
func (e *env) trialOffered(user string) error {
	e.t.Helper()
	offer, err := e.svc.AvailableTrial(e.t.Context(), user, webClient)
	if err != nil {
		e.t.Fatal(err)
	}
	return offer.Unavailable
}

// 免费试用只给现在没有会员、没有订阅、没领过的用户，领到时立即生效。能领 ⇔ 领取通过：同一组情况分别看 AvailableTrial 和
// StartTrial。
func TestTrial_ListMatchesStart(t *testing.T) {
	newcomers := map[string]bool{}
	setup := func(t *testing.T) (*env, *domain.Trial) {
		e := newEnv(t)
		e.svc.AddEligibilityRule(domain.Definition{Name: "new_user", Title: "注册 7 天内的新用户"}, func(_ context.Context, q domain.EligibilityQuery) (bool, error) {
			if !q.Trial {
				t.Errorf("判断试用时标明是试用：%+v", q)
			}
			return newcomers[q.UserID], nil
		})
		return e, e.trial(2, "P3D", "new_user")
	}
	for _, c := range []struct {
		name    string
		prepare func(e *env, tr *domain.Trial, user string)
		want    error
	}{
		{"能领", func(*env, *domain.Trial, string) {}, nil},
		{"不满足规则", func(_ *env, _ *domain.Trial, user string) { delete(newcomers, user) }, domain.ErrTrialUnavailable},
		{"有更高级别的会员", func(e *env, _ *domain.Trial, user string) {
			e.buy(user, e.listing(e.product(maxMonthCard()), 9800), 1)
		}, domain.ErrTrialUnavailable},
		{"有同级的会员", func(e *env, _ *domain.Trial, user string) {
			e.buy(user, e.listing(e.product(proMonthCard()), 5800), 1)
		}, domain.ErrTrialUnavailable},
		{"有更低级别的会员", func(e *env, _ *domain.Trial, user string) {
			e.buy(user, e.listing(e.product(basicMonthCard()), 2500), 1)
		}, domain.ErrTrialUnavailable},
		{"有订阅", func(e *env, _ *domain.Trial, user string) {
			e.subscribe(user, 1, domain.OwnershipPurchased, domain.SubscriptionActive)
		}, domain.ErrSubscriptionActive},
		{"已领过", func(e *env, _ *domain.Trial, user string) {
			if _, err := e.svc.StartTrial(e.t.Context(), user, webClient); err != nil {
				e.t.Fatal(err)
			}
			e.advance(4 * day)
		}, domain.ErrTrialUsed},
		{"试用停用", func(e *env, tr *domain.Trial, _ string) {
			tr.Enabled = false
			if err := e.svc.SaveTrial(e.t.Context(), tr); err != nil {
				e.t.Fatal(err)
			}
		}, domain.ErrTrialUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, tr := setup(t)
			user := newUser()
			newcomers[user] = true
			c.prepare(e, tr, user)
			offered := e.trialOffered(user)
			_, err := e.svc.StartTrial(t.Context(), user, webClient)
			wantIs(t, err, c.want)
			if offered != c.want {
				t.Fatalf("列出 = %v，领取 = %v", offered, err)
			}
		})
	}
	t.Run("从没设置过试用", func(t *testing.T) {
		e := newEnv(t)
		user := newUser()
		if got := e.trialOffered(user); got != domain.ErrTrialUnavailable {
			t.Fatalf("%v", got)
		}
		_, err := e.svc.StartTrial(t.Context(), user, webClient)
		wantIs(t, err, domain.ErrTrialUnavailable)
	})
}

// 领到的试用立即生效、按设置的级别和时长；之后买的同级卡排在试用后面。
func TestTrial_StartsNow(t *testing.T) {
	e := newEnv(t)
	e.trial(2, "P3D")
	user := newUser()
	a, err := e.svc.StartTrial(t.Context(), user, webClient)
	if err != nil || a.Source != domain.AwardTrial || a.Level != 2 || a.Duration != "P3D" {
		t.Fatalf("领取：%+v %v", a, err)
	}
	e.buy(user, e.listing(e.product(proMonthCard()), 5800), 1)
	start := e.clock
	wantWindows(t, e.cardWindows(user), window{2, start, start.Add(3 * day)}, window{2, start.Add(3 * day), start.Add(3*day).AddDate(0, 1, 0)})
}

// 停用后不能再领，已领取的不受影响。
func TestTrial_DisableKeepsClaimed(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	tr := e.trial(2, "P3D")
	early := newUser()
	if _, err := e.svc.StartTrial(ctx, early, webClient); err != nil {
		t.Fatal(err)
	}
	tr.Enabled = false
	if err := e.svc.SaveTrial(ctx, tr); err != nil {
		t.Fatal(err)
	}
	if e.level(early) != 2 {
		t.Fatal("已领取的照常有效")
	}
	_, err := e.svc.StartTrial(ctx, newUser(), webClient)
	wantIs(t, err, domain.ErrTrialUnavailable)
	if n, err := e.svc.TrialClaims(ctx); err != nil || n != 1 {
		t.Fatalf("领取人数：%d %v", n, err)
	}
}

// 保存试用时校验：级别已登记、时长合法且不超过 10 年、规则已登记；乐观锁。没启用、也没填的设置可以保存。
func TestTrial_Validation(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	for name, tr := range map[string]domain.Trial{
		"级别没登记":    {Enabled: true, Level: 4, Duration: "P3D"},
		"启用但没级别":   {Enabled: true, Duration: "P3D"},
		"时长不合法":    {Enabled: true, Level: 1, Duration: "3 天"},
		"时长超过上限":   {Enabled: true, Level: 1, Duration: "P11Y"},
		"启用但没时长":   {Enabled: true, Level: 1},
		"规则没登记":    {Enabled: true, Level: 1, Duration: "P3D", Conditions: domain.Conditions{Rules: []string{"nope"}}},
		"写了会员级别条件": {Enabled: true, Level: 1, Duration: "P3D", Conditions: domain.Conditions{MinLevel: 1}},
	} {
		if ae, ok := errs.As(e.svc.SaveTrial(ctx, &tr)); !ok || ae.Code != "billing_trial_invalid" {
			t.Errorf("%s：%v", name, ae)
		}
	}
	if err := e.svc.SaveTrial(ctx, &domain.Trial{}); err != nil {
		t.Fatalf("空的停用设置可以保存：%v", err)
	}
	tr := e.trial(1, "P3D")
	if tr.Version != 2 {
		t.Fatalf("每次保存版本加 1：%+v", tr)
	}
	stale := *tr
	stale.Version = 1
	wantIs(t, e.svc.SaveTrial(ctx, &stale), domain.ErrTrialConflict)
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
	e.trial(2, "P3D", "new_user")
	if _, err := e.svc.StartTrial(t.Context(), newUser(), webClient); err != nil {
		t.Fatal(err)
	}
	if calls == 0 || inTx != 0 {
		t.Fatalf("规则调用 %d 次，其中在事务里 %d 次", calls, inTx)
	}
}

// 判断条件之后、锁住设置之前，后台改了设置：按锁住的新版本重新判断条件，不按旧版本的判断结果发放。
func TestTrial_ChangedAfterRulesRechecked(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	var tr *domain.Trial
	e.svc.AddEligibilityRule(domain.Definition{Name: "new_user", Title: "新用户"}, func(ctx context.Context, _ domain.EligibilityQuery) (bool, error) {
		if len(tr.Conditions.Rules) == 1 {
			tr.Conditions.Rules = []string{"new_user", "never_paid"}
			if err := e.svc.SaveTrial(ctx, tr); err != nil {
				return false, err
			}
		}
		return true, nil
	})
	e.svc.AddEligibilityRule(domain.Definition{Name: "never_paid", Title: "没付过款"}, func(context.Context, domain.EligibilityQuery) (bool, error) {
		return false, nil
	})
	tr = e.trial(2, "P3D", "new_user")
	_, err := e.svc.StartTrial(ctx, newUser(), webClient)
	wantIs(t, err, domain.ErrTrialUnavailable)
	if n, err := e.svc.TrialClaims(ctx); err != nil || n != 0 {
		t.Fatalf("没有发放：%d %v", n, err)
	}
}

// 选商品（优惠、订单筛选）：按类型、状态先筛再取最新的 20 个，较早创建的合法商品不会被后建的其它商品挤掉。
func TestProductOptions_FilterBeforeLimit(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	card := e.product(proMonthCard())
	for i := range 25 {
		e.product(domain.Product{Code: "sub_" + string(rune('a'+i)), Kind: domain.ProductSubscription, Title: "订阅", Level: 2})
	}
	f := domain.ProductFilter{Kind: []domain.ProductKind{domain.ProductMembershipCard},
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
