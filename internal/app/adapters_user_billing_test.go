package app

import (
	"testing"
	"time"
	"uuid"

	billingdomain "app.local/internal/modules/billing/domain"
	billingtest "app.local/internal/modules/billing/domain/domaintest"
)

// 有没用完的付费会员卡时长（正在使用或排队）时注销要用户确认放弃；试用、授予的时长和已经用完的不算。确认注销后
// billing 删掉这个用户的会员数据，排队的时长作废。
func TestUserBilling_DeletionBlockers(t *testing.T) {
	store := billingtest.NewStore()
	d := store.Deps()
	d.Config = billingdomain.Config{Location: time.UTC, Currency: "CNY"}
	svc := billingdomain.NewService(d)
	svc.SetLevels(billingdomain.Level{Level: 1, Title: "基础版"})
	a := userBilling{svc}
	user := uuid.NewV7().String()
	now := time.Now()
	term := func(src billingdomain.SourceType, start, end time.Time) {
		t.Helper()
		tm := &billingdomain.Term{ID: uuid.NewV7().String(), UserID: user, Level: 1, SourceType: src, SourceID: uuid.NewV7().String(),
			GrantedAt: start, Duration: "P1M", Count: 1}
		if err := store.CreateTerm(t.Context(), tm); err != nil {
			t.Fatal(err)
		}
		if err := store.InsertSegment(t.Context(), &billingdomain.Segment{ID: uuid.NewV7().String(), UserID: user, Level: 1,
			SourceType: src, SourceID: tm.SourceID, TermID: tm.ID, StartsAt: start, EndsAt: end}); err != nil {
			t.Fatal(err)
		}
	}
	term(billingdomain.SourceAward, now.Add(-time.Hour), now.Add(24*time.Hour))
	term(billingdomain.SourceOrder, now.AddDate(0, -2, 0), now.AddDate(0, -1, 0))
	if bs, err := a.DeletionBlockers(t.Context(), user); err != nil || len(bs) != 0 {
		t.Fatalf("只有授予的时长和用完的付费时长：%+v %v", bs, err)
	}
	term(billingdomain.SourceOrder, now.Add(24*time.Hour), now.AddDate(0, 1, 1))
	bs, err := a.DeletionBlockers(t.Context(), user)
	if err != nil || len(bs) != 1 {
		t.Fatalf("%+v %v", bs, err)
	}
	if b := bs[0]; b.Code != deletionMembershipRemaining || !b.Acknowledgeable {
		t.Fatalf("%+v", b)
	}
	if m, err := svc.Membership(t.Context(), user); err != nil || len(m.Queued) != 1 {
		t.Fatalf("注销前付费时长在排队：%+v %v", m, err)
	}

	if err := svc.DeleteUserData(t.Context(), user); err != nil {
		t.Fatal(err)
	}
	m, err := svc.Membership(t.Context(), user)
	if err != nil || m.Level != 0 || len(m.Queued) != 0 || len(m.Current) != 0 {
		t.Fatalf("确认注销后排队的时长作废：%+v %v", m, err)
	}
	if lvl, err := svc.Level(t.Context(), user); err != nil || lvl != 0 {
		t.Fatalf("级别为 0：%d %v", lvl, err)
	}
	if bs, err := a.DeletionBlockers(t.Context(), user); err != nil || len(bs) != 0 {
		t.Fatalf("作废后不再有要确认的事项：%+v %v", bs, err)
	}
}
