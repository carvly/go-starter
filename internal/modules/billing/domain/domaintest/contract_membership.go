package domaintest

import (
	"context"
	"testing"
	"time"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
)

// membershipContract 锁住会员时长、时段、快照和变动记录的存储语义。
func membershipContract(t *testing.T, s Stores) {
	ctx := t.Context()
	user, other := id(), id()
	order := id()
	term := &domain.Term{ID: id(), UserID: user, Level: 2, SourceType: domain.SourceOrder, SourceID: order, GrantedAt: base,
		Duration: "P1M", Count: 3}
	check(t, s.Memberships.CreateTerm(ctx, term))
	if term.CreatedAt.IsZero() {
		t.Fatal("CreateTerm 回填 created_at")
	}
	award := &domain.Term{ID: id(), UserID: user, Level: 1, SourceType: domain.SourceAward, SourceID: id(), GrantedAt: base.Add(-time.Hour),
		Duration: "P7D", Count: 1}
	check(t, s.Memberships.CreateTerm(ctx, award))
	check(t, s.Memberships.CreateTerm(ctx, &domain.Term{ID: id(), UserID: other, Level: 1, SourceType: domain.SourceOrder, SourceID: id(),
		GrantedAt: base, Duration: "P1M", Count: 1}))

	got, err := s.Memberships.TermBySource(ctx, domain.SourceOrder, order)
	check(t, err)
	same(t, "时长", term, got)
	_, err = s.Memberships.TermBySource(ctx, domain.SourceAward, order)
	wantErr(t, err, domain.ErrTermNotFound)
	terms, err := s.Memberships.TermsByUser(ctx, user)
	check(t, err)
	if len(terms) != 2 || terms[0].ID != award.ID {
		t.Fatalf("TermsByUser 按原始发放时刻排序、只含这个用户：%+v", terms)
	}

	remaining := 36*time.Hour + 1500*time.Microsecond
	got.RevokedAt = ptr(base.Add(2 * time.Hour))
	check(t, s.Memberships.SaveTerm(ctx, got))
	again, err := s.Memberships.TermBySource(ctx, domain.SourceOrder, order)
	check(t, err)
	if !again.RevokedAt.Equal(base.Add(2 * time.Hour)) {
		t.Fatalf("SaveTerm 保存收回时刻：%+v", again)
	}
	same(t, "收回后其它事实不变", &domain.Term{ID: term.ID, UserID: term.UserID, Level: term.Level, SourceType: term.SourceType,
		SourceID: term.SourceID, GrantedAt: term.GrantedAt, Duration: term.Duration, Count: term.Count, RevokedAt: again.RevokedAt,
		CreatedAt: again.CreatedAt, UpdatedAt: again.UpdatedAt}, again)

	card := &domain.Segment{ID: id(), UserID: user, Level: 2, SourceType: domain.SourceOrder, SourceID: order, TermID: term.ID,
		StartsAt: base, EndsAt: base.AddDate(0, 1, 0)}
	sub := &domain.Segment{ID: id(), UserID: user, Level: 3, SourceType: domain.SourceSubscription, SourceID: id(), ProductID: id(),
		StartsAt: base.Add(-time.Hour), EndsAt: base.Add(time.Hour)}
	for _, seg := range []*domain.Segment{card, sub} {
		check(t, s.Memberships.InsertSegment(ctx, seg))
	}
	segs, err := s.Memberships.Segments(ctx, user)
	check(t, err)
	if len(segs) != 2 || segs[0].ID != sub.ID {
		t.Fatalf("Segments 按开始时间排序：%+v", segs)
	}
	same(t, "订阅时段", sub, segs[0])
	same(t, "卡时段", card, segs[1])
	all, err := page.New(1, 10)
	check(t, err)
	paged, err := s.Memberships.PageSegmentsByUser(ctx, user, all)
	check(t, err)
	if paged.Total != 2 || len(paged.Items) != 2 || paged.Items[0].ID != card.ID || paged.Items[1].ID != sub.ID {
		t.Fatalf("PageSegmentsByUser 按开始时间倒序：%+v", paged)
	}
	bySource, err := s.Memberships.SegmentsBySource(ctx, domain.SourceOrder, order)
	check(t, err)
	if len(bySource) != 1 || bySource[0].ID != card.ID {
		t.Fatalf("SegmentsBySource：%+v", bySource)
	}
	check(t, s.Memberships.EndSegment(ctx, card.ID, base.Add(time.Hour)))
	check(t, s.Memberships.DeleteSegment(ctx, sub.ID))
	segs, err = s.Memberships.Segments(ctx, user)
	check(t, err)
	if len(segs) != 1 || !segs[0].EndsAt.Equal(base.Add(time.Hour)) {
		t.Fatalf("截断和删除后：%+v", segs)
	}

	st, err := s.Memberships.State(ctx, user)
	check(t, err)
	if st.Level != 0 || st.ValidUntil != nil || st.Version != 0 {
		t.Fatalf("没有快照时读到级别 0：%+v", st)
	}
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		check(t, s.Memberships.LockUser(ctx, user))
		st, err := s.Memberships.LockState(ctx, user)
		if err != nil {
			return err
		}
		if st.Level != 0 || st.Version != 0 {
			t.Errorf("没有快照时建一行级别 0、版本 0：%+v", st)
		}
		st.Level, st.Version, st.ValidUntil = 2, 1, ptr(base.Add(time.Hour))
		return s.Memberships.SaveState(ctx, st)
	}))
	st, err = s.Memberships.State(ctx, user)
	check(t, err)
	if st.Level != 2 || st.Version != 1 || !st.ValidUntil.Equal(base.Add(time.Hour)) {
		t.Fatalf("读回保存的快照：%+v", st)
	}
	due, err := s.Memberships.DueStates(ctx, base.Add(time.Hour-time.Second), 10)
	check(t, err)
	if len(due) != 0 {
		t.Fatalf("还没到 valid_until：%+v", due)
	}
	due, err = s.Memberships.DueStates(ctx, base.Add(time.Hour), 10)
	check(t, err)
	if len(due) != 1 || due[0].UserID != user {
		t.Fatalf("valid_until 已到（含等于）：%+v", due)
	}

	refund := id()
	c1 := &domain.MembershipChange{ID: id(), UserID: user, TermID: term.ID, SourceType: domain.SourceOrder, SourceID: order, Level: 2,
		Kind: domain.ChangeRevoked, Cause: domain.CauseRefund, CauseID: refund,
		Before: domain.TermPosition{StartsAt: ptr(base), EndsAt: ptr(base.AddDate(0, 1, 0))},
		After:  domain.TermPosition{StartsAt: ptr(base), EndsAt: ptr(base.Add(time.Hour)), Remaining: &remaining}}
	c2 := &domain.MembershipChange{ID: id(), UserID: user, TermID: award.ID, SourceType: domain.SourceAward, SourceID: award.SourceID, Level: 1,
		Kind: domain.ChangeAdded, Cause: domain.CauseAward, CauseID: award.SourceID}
	check(t, s.Memberships.CreateChanges(ctx, []*domain.MembershipChange{c1, c2}))
	byCause, err := s.Memberships.ChangesByCause(ctx, domain.CauseRefund, refund)
	check(t, err)
	if len(byCause) != 1 || byCause[0].After.Remaining == nil || *byCause[0].After.Remaining != remaining ||
		!byCause[0].Before.EndsAt.Equal(base.AddDate(0, 1, 0)) {
		t.Fatalf("按起因读回变动记录（含前后位置）：%+v", byCause)
	}
	bySrc, err := s.Memberships.ChangesBySource(ctx, domain.SourceOrder, order)
	check(t, err)
	if len(bySrc) != 1 || bySrc[0].ID != c1.ID {
		t.Fatalf("按来源读：%+v", bySrc)
	}
	first, err := page.New(1, 1)
	check(t, err)
	byUser, err := s.Memberships.PageChangesByUser(ctx, user, first)
	check(t, err)
	if byUser.Total != 2 || len(byUser.Items) != 1 || byUser.Items[0].ID != c2.ID {
		t.Fatalf("按用户分页读，时间倒序：%+v", byUser)
	}
}

func userDataContract(t *testing.T, s Stores) {
	ctx := t.Context()
	users := []string{
		"01900000-0000-7000-8000-000000000001", "01900000-0000-7000-8000-000000000002",
		"01900000-0000-7000-8000-000000000003", "01900000-0000-7000-8000-000000000004",
	}
	check(t, s.Memberships.InsertSegment(ctx, &domain.Segment{ID: id(), UserID: users[0], Level: 1, SourceType: domain.SourceOrder,
		SourceID: id(), TermID: id(), StartsAt: base, EndsAt: base.Add(time.Hour)}))
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		_, err := s.Memberships.LockState(ctx, users[1])
		return err
	}))
	term := &domain.Term{ID: id(), UserID: users[2], Level: 1, SourceType: domain.SourceAward, SourceID: id(), GrantedAt: base, Duration: "P1M", Count: 1}
	check(t, s.Memberships.CreateTerm(ctx, term))
	check(t, s.Memberships.CreateChanges(ctx, []*domain.MembershipChange{{ID: id(), UserID: users[3], TermID: id(), SourceType: domain.SourceAward,
		SourceID: id(), Level: 1, Kind: domain.ChangeAdded, Cause: domain.CauseAward}}))
	// 订单是财务记录，不算要清理的用户数据。
	check(t, s.Orders.Create(ctx, validOrder("01900000-0000-7000-8000-000000000009")))

	ids, err := s.UserData.UserIDsAfter(ctx, "", 2)
	check(t, err)
	if len(ids) != 2 || ids[0] != users[0] || ids[1] != users[1] {
		t.Fatalf("第一批：%v", ids)
	}
	ids, err = s.UserData.UserIDsAfter(ctx, ids[1], 10)
	check(t, err)
	if len(ids) != 2 || ids[0] != users[2] || ids[1] != users[3] {
		t.Fatalf("第二批：%v", ids)
	}
	for _, u := range users {
		check(t, s.UserData.DeleteUserData(ctx, u))
	}
	check(t, s.UserData.DeleteUserData(ctx, users[0]))
	ids, err = s.UserData.UserIDsAfter(ctx, "", 10)
	check(t, err)
	if len(ids) != 0 {
		t.Fatalf("删除后没有剩余：%v", ids)
	}
	if os, _, err := s.Orders.PageByUser(ctx, "01900000-0000-7000-8000-000000000009", "", 10); err != nil || len(os) != 1 {
		t.Fatalf("订单保留：%d %v", len(os), err)
	}
}
