package domaintest

import (
	"context"
	"testing"

	"app.local/internal/kit/page"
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
	admin := &domain.Award{ID: id(), UserID: user, Source: domain.AwardCompensation, SourceRef: "incident-1", ProductID: id(), Quantity: 2, StaffID: staff, Reason: "故障补偿", IdempotencyKey: "award-key"}
	check(t, s.Awards.CreateAward(ctx, admin))
	check(t, s.Awards.CreateAward(ctx, &domain.Award{ID: id(), UserID: user, Source: domain.AwardAdmin, ProductID: id(), Quantity: 1}))

	trialA, trialB := id(), id()
	check(t, s.Awards.CreateAward(ctx, &domain.Award{ID: id(), UserID: id(), Source: domain.AwardTrial, SourceRef: trialA, ProductID: id(), Quantity: 1, Duration: "P3D", TierGroup: "plan"}))
	check(t, s.Awards.CreateAward(ctx, &domain.Award{ID: id(), UserID: id(), Source: domain.AwardTrial, SourceRef: trialA, ProductID: id(), Quantity: 1, Duration: "P3D", TierGroup: "plan"}))
	check(t, s.Awards.CreateAward(ctx, &domain.Award{ID: id(), UserID: id(), Source: domain.AwardRedeem, SourceRef: trialB, ProductID: id(), Quantity: 1}))
	claims, err := s.Awards.TrialClaims(ctx, []string{trialA, trialB})
	check(t, err)
	if len(claims) != 1 || claims[trialA] != 2 {
		t.Fatalf("TrialClaims 只数试用来源、按试用 ID：%v", claims)
	}
	if claims, err := s.Awards.TrialClaims(ctx, nil); err != nil || len(claims) != 0 {
		t.Fatalf("没有试用 ID 时为空：%v %v", claims, err)
	}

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
	business := &domain.Award{ID: id(), UserID: user, Source: domain.AwardBusiness, ProductID: id(), Quantity: 1, Reason: "邀请奖励", IdempotencyKey: "grant-1"}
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
