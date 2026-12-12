package domaintest

import (
	"context"
	"testing"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
)

// awardContract 锁住授予的读写：每人只能领一次免费试用（含已收回的），其它来源不受限制；收回记下时间、员工和原因。
func awardContract(t *testing.T, s Stores) {
	ctx := t.Context()
	user := id()
	trial := &domain.Award{ID: id(), UserID: user, Source: domain.AwardTrial, Level: 2, Duration: "P7D"}
	check(t, s.Awards.CreateAward(ctx, trial))
	if trial.CreatedAt.IsZero() {
		t.Fatal("CreateAward 回填 created_at")
	}
	got, err := s.Awards.GetAward(ctx, trial.ID)
	check(t, err)
	same(t, "试用", trial, got)
	wantErr(t, s.Awards.CreateAward(ctx, &domain.Award{ID: id(), UserID: user, Source: domain.AwardTrial, Level: 2, Duration: "P7D"}), domain.ErrTrialUsed)
	check(t, s.Awards.CreateAward(ctx, &domain.Award{ID: id(), UserID: user, Source: domain.AwardRedeem, SourceRef: id(), Level: 1, Duration: "P7D"}))
	check(t, s.Awards.CreateAward(ctx, &domain.Award{ID: id(), UserID: id(), Source: domain.AwardTrial, Level: 2, Duration: "P7D"}))

	staff := id()
	admin := &domain.Award{ID: id(), UserID: user, Source: domain.AwardCompensation, SourceRef: "incident-1", Level: 3, Duration: "P1M", StaffID: staff, Reason: "故障补偿", IdempotencyKey: "award-key"}
	check(t, s.Awards.CreateAward(ctx, admin))
	check(t, s.Awards.CreateAward(ctx, &domain.Award{ID: id(), UserID: user, Source: domain.AwardAdmin, Level: 1, Duration: "P1M"}))

	check(t, s.Awards.CreateAward(ctx, &domain.Award{ID: id(), UserID: id(), Source: domain.AwardTrial, Level: 1, Duration: "P3D"}))
	check(t, s.Awards.CreateAward(ctx, &domain.Award{ID: id(), UserID: id(), Source: domain.AwardRedeem, SourceRef: id(), Level: 1, Duration: "P3D"}))
	if n, err := s.Awards.TrialClaims(ctx); err != nil || n != 3 {
		t.Fatalf("TrialClaims 只数试用来源：%d %v", n, err)
	}
	for u, want := range map[string]bool{user: true, id(): false} {
		if got, err := s.Awards.TrialClaimed(ctx, u); err != nil || got != want {
			t.Fatalf("TrialClaimed(%s) = %v %v", u, got, err)
		}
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

	page1Request, _ := page.New(1, 2)
	page2Request, _ := page.New(2, 2)
	page1, err := s.Awards.PageAwardsByUser(ctx, user, page1Request)
	check(t, err)
	page2, err := s.Awards.PageAwardsByUser(ctx, user, page2Request)
	check(t, err)
	if len(page1.Items) != 2 || page1.Total != 4 || len(page2.Items) != 2 || page1.Items[0].ID == page2.Items[0].ID {
		t.Fatalf("分页：%+v %+v", page1, page2)
	}
	byKey, err := s.Awards.AwardByKey(ctx, staff, "award-key")
	check(t, err)
	if byKey.ID != admin.ID || byKey.IdempotencyKey != "award-key" {
		t.Fatalf("按员工幂等键读取：%+v", byKey)
	}
	dup := *admin
	dup.ID = id()
	wantErr(t, s.Awards.CreateAward(ctx, &dup), domain.ErrAwardKeyTaken)

	// 业务发放没有员工，幂等键在没有员工的授予之间唯一。
	business := &domain.Award{ID: id(), UserID: user, Source: domain.AwardBusiness, Level: 1, Duration: "P7D", Reason: "邀请奖励", IdempotencyKey: "grant-1"}
	check(t, s.Awards.CreateAward(ctx, business))
	byKey, err = s.Awards.AwardByKey(ctx, "", "grant-1")
	check(t, err)
	if byKey.ID != business.ID {
		t.Fatalf("按业务幂等键读取：%+v", byKey)
	}
	again := *business
	again.ID = id()
	wantErr(t, s.Awards.CreateAward(ctx, &again), domain.ErrAwardKeyTaken)
}
