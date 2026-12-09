package domaintest

import (
	"context"
	"testing"

	"app.local/internal/modules/billing/domain"
)

// trialContract 锁住免费试用的读写：每个档位组最多一份启用的（停用的不受限制），乐观锁更新，按档位组读出启用的。
func trialContract(t *testing.T, s Stores) {
	ctx := t.Context()
	mk := func(group string, status domain.TrialStatus) *domain.Trial {
		return &domain.Trial{ID: id(), TierGroup: group, ProductID: id(), Duration: "P3D",
			Conditions: domain.Conditions{Rules: []string{"new_user"}}, Status: status, Version: 1}
	}
	plan := mk("plan", domain.TrialActive)
	check(t, s.Trials.CreateTrial(ctx, plan))
	if plan.CreatedAt.IsZero() || plan.UpdatedAt.IsZero() {
		t.Fatal("CreateTrial 回填时间")
	}
	got, err := s.Trials.GetTrial(ctx, plan.ID)
	check(t, err)
	same(t, "读回", plan, got)
	_, err = s.Trials.GetTrial(ctx, id())
	wantErr(t, err, domain.ErrTrialNotFound)

	wantErr(t, s.Trials.CreateTrial(ctx, mk("plan", domain.TrialActive)), domain.ErrTrialGroupTaken)
	old := mk("plan", domain.TrialInactive)
	check(t, s.Trials.CreateTrial(ctx, old))
	team := mk("team", domain.TrialActive)
	check(t, s.Trials.CreateTrial(ctx, team))

	old.Status = domain.TrialActive
	wantErr(t, s.Trials.UpdateTrial(ctx, old), domain.ErrTrialGroupTaken)
	got.Duration, got.Conditions = "P7D", domain.Conditions{}
	check(t, s.Trials.UpdateTrial(ctx, got))
	if got.Version != 2 {
		t.Fatalf("修改后版本 = %d", got.Version)
	}
	again, err := s.Trials.GetTrial(ctx, plan.ID)
	check(t, err)
	if again.Duration != "P7D" || again.Conditions.Rules != nil || again.Version != 2 || !again.CreatedAt.Equal(plan.CreatedAt) {
		t.Fatalf("修改后读回 = %+v", again)
	}
	stale := *again
	stale.Version = 1
	wantErr(t, s.Trials.UpdateTrial(ctx, &stale), domain.ErrTrialConflict)
	missing := mk("plan", domain.TrialInactive)
	wantErr(t, s.Trials.UpdateTrial(ctx, missing), domain.ErrTrialNotFound)

	again.Status = domain.TrialInactive
	check(t, s.Trials.UpdateTrial(ctx, again))
	old.Version = 1
	check(t, s.Trials.UpdateTrial(ctx, old))

	all, err := s.Trials.AllTrials(ctx)
	check(t, err)
	if len(all) != 3 || all[0].ID != plan.ID || all[1].ID != old.ID || all[2].ID != team.ID {
		t.Fatalf("AllTrials 按创建先后：%+v", all)
	}
	active, err := s.Trials.ActiveTrials(ctx)
	check(t, err)
	if len(active) != 2 || active[0].ID != old.ID || active[1].ID != team.ID {
		t.Fatalf("ActiveTrials 只列启用的，按档位组：%+v", active)
	}
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		locked, err := s.Trials.LockActiveTrial(ctx, "plan")
		if err != nil {
			return err
		}
		if locked.ID != old.ID {
			t.Fatalf("按档位组读出启用的：%+v", locked)
		}
		_, err = s.Trials.LockActiveTrial(ctx, "nope")
		wantErr(t, err, domain.ErrTrialNotFound)
		return nil
	}))
}
