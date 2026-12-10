package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"app.local/internal/modules/billing"
	userdomain "app.local/internal/modules/user/domain"
)

// 搭好就能用：业务能力清单预置了会员、积分和常用的资格条件，后台建商品、试用、优惠时有东西可选，不用先改代码。
func TestBillingCapabilities_DefaultCatalog(t *testing.T) {
	d := buildModules(newZeroInfra(), testModuleConfigs(t)).Billing.Service.Definitions()
	if len(d.TierGroups) != 1 || d.TierGroups[0].Name != "plan" || len(d.TierGroups[0].Levels) != 2 {
		t.Fatalf("预置会员（基础版、专业版）：%+v", d.TierGroups)
	}
	if len(d.Quotas) != 1 || d.Quotas[0].Name != "credits" || d.Quotas[0].Title != "积分" {
		t.Fatalf("预置积分：%+v", d.Quotas)
	}
	var rules []string
	for _, r := range d.EligibilityRules {
		rules = append(rules, r.Name)
	}
	if fmt.Sprint(rules) != "[never_paid lapsed_member new_user]" {
		t.Fatalf("预置资格条件：%v", rules)
	}
}

type paidFunc func(string) (bool, error)

func (f paidFunc) HasPaid(_ context.Context, userID string) (bool, error) { return f(userID) }

type levelFunc func(string, string) (int, error)

func (f levelFunc) TierLevel(_ context.Context, userID, group string) (int, error) {
	return f(userID, group)
}

type signupFunc func(string) (time.Time, error)

func (f signupFunc) SignedUpAt(_ context.Context, userID string) (time.Time, error) { return f(userID) }

func TestBillingRules_NeverPaid(t *testing.T) {
	paid := paidFunc(func(u string) (bool, error) { return u == "payer", nil })
	rule := neverPaid(paid)
	for user, want := range map[string]bool{"payer": false, "fresh": true} {
		if ok, err := rule(t.Context(), billing.EligibilityQuery{UserID: user}); err != nil || ok != want {
			t.Fatalf("%s：%v %v", user, ok, err)
		}
	}
	boom := errors.New("boom")
	if _, err := neverPaid(paidFunc(func(string) (bool, error) { return false, boom }))(t.Context(), billing.EligibilityQuery{}); !errors.Is(err, boom) {
		t.Fatalf("查不到付款记录时报错，不当成没付过：%v", err)
	}
}

func TestBillingRules_LapsedMember(t *testing.T) {
	paid := paidFunc(func(u string) (bool, error) { return u != "fresh", nil })
	levels := levelFunc(func(u, group string) (int, error) {
		if group != "plan" {
			return 0, fmt.Errorf("按登记的档位组判断，不是 %s", group)
		}
		if u == "member" {
			return 1, nil
		}
		return 0, nil
	})
	rule := lapsedMember(paid, levels, "plan")
	for user, want := range map[string]bool{"fresh": false, "member": false, "lapsed": true} {
		if ok, err := rule(t.Context(), billing.EligibilityQuery{UserID: user}); err != nil || ok != want {
			t.Fatalf("%s：%v %v", user, ok, err)
		}
	}
}

func TestBillingRules_SignedUpWithin(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	signedUp := map[string]time.Time{"new": now.Add(-7*24*time.Hour + time.Second), "old": now.Add(-7 * 24 * time.Hour)}
	rule := signedUpWithin(signupFunc(func(u string) (time.Time, error) {
		at, ok := signedUp[u]
		if !ok {
			return time.Time{}, fmt.Errorf("get user: %w", userdomain.ErrNotFound)
		}
		return at, nil
	}), 7*24*time.Hour, func() time.Time { return now })
	for user, want := range map[string]bool{"new": true, "old": false, "gone": false} {
		if ok, err := rule(t.Context(), billing.EligibilityQuery{UserID: user}); err != nil || ok != want {
			t.Fatalf("%s：%v %v", user, ok, err)
		}
	}
}
