package domaintest

import (
	"context"
	"testing"

	"app.local/internal/modules/billing/domain"
)

// awardContract 锁住授予的读写：同一用户同一档位组只能试用一次（含已收回的），其它来源不受限制；收回记下时间、员工和原因。
func awardContract(t *testing.T, s Stores) {
	ctx := t.Context()
	user := id()
	trial := &domain.Award{ID: id(), UserID: user, Source: domain.AwardTrial, ProductID: id(), Quantity: 1, Duration: "P7D", TierGroup: "plan"}
	check(t, s.Awards.CreateAward(ctx, trial))
	if trial.CreatedAt.IsZero() {
		t.Fatal("CreateAward 回填 created_at")
	}
	got, err := s.Awards.GetAward(ctx, trial.ID)
	check(t, err)
	same(t, "试用", trial, got)
	wantErr(t, s.Awards.CreateAward(ctx, &domain.Award{ID: id(), UserID: user, Source: domain.AwardTrial, ProductID: id(), Quantity: 1, Duration: "P7D", TierGroup: "plan"}), domain.ErrTrialUsed)
	check(t, s.Awards.CreateAward(ctx, &domain.Award{ID: id(), UserID: user, Source: domain.AwardTrial, ProductID: id(), Quantity: 1, Duration: "P7D", TierGroup: "team"}))
	check(t, s.Awards.CreateAward(ctx, &domain.Award{ID: id(), UserID: id(), Source: domain.AwardTrial, ProductID: id(), Quantity: 1, Duration: "P7D", TierGroup: "plan"}))

	staff := id()
	admin := &domain.Award{ID: id(), UserID: user, Source: domain.AwardCompensation, SourceRef: "incident-1", ProductID: id(), Quantity: 2, StaffID: staff, Reason: "故障补偿"}
	check(t, s.Awards.CreateAward(ctx, admin))
	check(t, s.Awards.CreateAward(ctx, &domain.Award{ID: id(), UserID: user, Source: domain.AwardAdmin, ProductID: id(), Quantity: 1}))

	groups, err := s.Awards.TrialGroups(ctx, user)
	check(t, err)
	if len(groups) != 2 || groups[0] != "plan" || groups[1] != "team" {
		t.Fatalf("TrialGroups 只列试用的组，按名字排序：%v", groups)
	}

	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		locked, err := s.Awards.LockAward(ctx, admin.ID)
		if err != nil {
			return err
		}
		same(t, "加锁读出", admin, locked)
		return s.Awards.RevokeAward(ctx, admin.ID, base, staff, "发错了")
	}))
	got, err = s.Awards.GetAward(ctx, admin.ID)
	check(t, err)
	if got.RevokedAt == nil || !got.RevokedAt.Equal(base) || got.RevokedBy != staff || got.RevokeReason != "发错了" {
		t.Fatalf("收回：%+v", got)
	}
	_, err = s.Awards.GetAward(ctx, id())
	wantErr(t, err, domain.ErrAwardNotFound)
	wantErr(t, s.Awards.RevokeAward(ctx, id(), base, "", ""), domain.ErrAwardNotFound)

	page1, next, err := s.Awards.PageAwardsByUser(ctx, user, "", 2)
	check(t, err)
	page2, last, err := s.Awards.PageAwardsByUser(ctx, user, next, 2)
	check(t, err)
	if len(page1) != 2 || next == "" || len(page2) != 2 || last != "" || page1[0].ID == page2[0].ID {
		t.Fatalf("分页：%d %q %d %q", len(page1), next, len(page2), last)
	}
	_, _, err = s.Awards.PageAwardsByUser(ctx, user, "bad", 2)
	wantErr(t, err, domain.ErrInvalidCursor)
}
