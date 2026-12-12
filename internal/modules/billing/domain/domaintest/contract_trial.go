package domaintest

import (
	"context"
	"testing"

	"app.local/internal/modules/billing/domain"
)

// trialContract 锁住免费试用设置的读写：全项目一行，没保存过时读到未启用、版本 0；保存是乐观锁的 upsert。
func trialContract(t *testing.T, s Stores) {
	ctx := t.Context()
	got, err := s.Trials.GetTrial(ctx)
	check(t, err)
	if got.Enabled || got.Version != 0 || got.Level != 0 {
		t.Fatalf("没保存过时是未启用、版本 0：%+v", got)
	}
	v := &domain.Trial{Enabled: true, Level: 2, Duration: "P3D", Conditions: domain.Conditions{Rules: []string{"new_user"}}}
	check(t, s.Trials.SaveTrial(ctx, v))
	if v.Version != 1 || v.UpdatedAt.IsZero() {
		t.Fatalf("第一次保存后版本 1：%+v", v)
	}
	got, err = s.Trials.GetTrial(ctx)
	check(t, err)
	same(t, "读回", v, got)

	stale := &domain.Trial{Enabled: false, Level: 1, Duration: "P7D"}
	wantErr(t, s.Trials.SaveTrial(ctx, stale), domain.ErrTrialConflict)
	got.Duration, got.Enabled, got.Conditions = "P7D", false, domain.Conditions{}
	check(t, s.Trials.SaveTrial(ctx, got))
	if got.Version != 2 {
		t.Fatalf("修改后版本 = %d", got.Version)
	}
	again, err := s.Trials.GetTrial(ctx)
	check(t, err)
	if again.Duration != "P7D" || again.Enabled || again.Conditions.Rules != nil || again.Version != 2 {
		t.Fatalf("修改后读回 = %+v", again)
	}
	old := *again
	old.Version = 1
	wantErr(t, s.Trials.SaveTrial(ctx, &old), domain.ErrTrialConflict)
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		locked, err := s.Trials.LockTrial(ctx)
		if err != nil {
			return err
		}
		if locked.Version != 2 {
			t.Fatalf("加锁读出：%+v", locked)
		}
		return nil
	}))
}
