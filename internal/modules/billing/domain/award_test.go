package domain_test

import (
	"errors"
	"slices"
	"testing"

	"app.local/internal/kit/errs"
	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/events"
)

// award 是员工给 user 补偿 level 级、duration 的会员。
func (e *env) award(user string, level int, duration string) *domain.Award {
	e.t.Helper()
	e.users.Live[user] = true
	a, err := e.svc.GrantAward(e.t.Context(), domain.AwardInput{
		UserID: user, Level: level, Duration: duration, Source: domain.AwardCompensation, StaffID: newUser(), Reason: "故障补偿",
	})
	if err != nil {
		e.t.Fatalf("GrantAward: %v", err)
	}
	return a
}

func (e *env) revoke(a *domain.Award) {
	e.t.Helper()
	if err := e.svc.RevokeAward(e.t.Context(), a.ID, newUser(), "发错了"); err != nil {
		e.t.Fatalf("RevokeAward: %v", err)
	}
}

// 授予和买一样放置：同级的时长接在已有的卡后面；事件原因是 award。
func TestAward_ChainsLikePurchase(t *testing.T) {
	e := newEnv(t)
	p := e.product(proMonthCard())
	user := newUser()
	e.buy(user, e.listing(p, 5800), 1)
	e.award(user, 2, "P1M")
	if lvl, until := e.level(user), e.planUntil(user); lvl != 2 || !until.Equal(date(3, 15)) {
		t.Fatalf("补偿的一个月接在付费卡后面：%d %s", lvl, until)
	}
	other := newUser()
	e.award(other, 1, "P7D")
	if last := e.pub.Events[len(e.pub.Events)-1]; last.UserID != other || last.Level != 1 || last.Reason != events.ReasonAward {
		t.Fatalf("授予的事件：%+v", last)
	}
}

// 收回授予：已经开始的截到现在，排在它后面的付费卡前移补上。
func TestAward_RevokeMovesLaterCardsForward(t *testing.T) {
	e := newEnv(t)
	p := e.product(proMonthCard())
	user := newUser()
	a := e.award(user, 2, "P1M")
	e.buy(user, e.listing(p, 5800), 1)
	e.advance(10 * day)
	events0 := len(e.pub.Events)
	e.revoke(a)
	if lvl, until := e.level(user), e.planUntil(user); lvl != 2 || !until.Equal(date(2, 25)) {
		t.Fatalf("付费卡从现在开始：%d %s", lvl, until)
	}
	if len(e.pub.Events) != events0 {
		t.Errorf("一直是同一级，不发事件：%+v", e.pub.Events[events0:])
	}
	got, err := e.svc.Awards(t.Context(), user, firstPage(t))
	if err != nil || len(got.Items) != 1 || got.Items[0].RevokedAt == nil || got.Items[0].RevokeReason != "发错了" {
		t.Fatalf("记下收回：%+v %v", got, err)
	}
	m, err := e.svc.UserMembershipChanges(t.Context(), user, firstPage(t))
	if err != nil || !slices.ContainsFunc(m.Items, func(c *domain.MembershipChange) bool {
		return c.SourceID == a.ID && c.Kind == domain.ChangeRevoked && c.Cause == domain.CauseAwardRevoke
	}) {
		t.Fatalf("收回授予留下记录：%+v %v", m, err)
	}
	n := m.Total
	e.revoke(a) // 重复收回什么也不做
	if m, _ := e.svc.UserMembershipChanges(t.Context(), user, firstPage(t)); m.Total != n {
		t.Fatal("重复收回不新增记录")
	}
	if last := e.pub.Events[len(e.pub.Events)-1]; len(e.pub.Events) != events0 && last.Reason != events.ReasonRevoked {
		t.Fatalf("收回的事件原因：%+v", last)
	}
}

// 退掉付费卡时，排在后面的授予前移。
func TestAward_MovesForwardWhenCardRefunded(t *testing.T) {
	e := newEnv(t)
	p := e.product(proMonthCard())
	user := newUser()
	o := e.buy(user, e.listing(p, 5800), 1)
	e.award(user, 2, "P1M")
	e.advance(10 * day)
	e.refund(o, o.AmountCents, 0)
	if lvl, until := e.level(user), e.planUntil(user); lvl != 2 || !until.Equal(date(2, 25)) {
		t.Fatalf("授予的一个月从现在开始：%d %s", lvl, until)
	}
}

// 校验：用户必须存在；级别必须已登记；时长不超过 P10Y；来源只能是员工的两种。
func TestAward_Validation(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	user := newUser()
	in := domain.AwardInput{UserID: user, Level: 3, Duration: "P1M", Source: domain.AwardAdmin}
	if _, err := e.svc.GrantAward(ctx, in); !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("用户不存在：%v", err)
	}
	e.users.Live[user] = true
	for name, mutate := range map[string]func(*domain.AwardInput){
		"级别没登记":     func(v *domain.AwardInput) { v.Level = 4 },
		"级别为 0":     func(v *domain.AwardInput) { v.Level = 0 },
		"时长超过 10 年": func(v *domain.AwardInput) { v.Duration = "P10Y1D" },
		"时长格式不对":    func(v *domain.AwardInput) { v.Duration = "30 天" },
	} {
		v := in
		mutate(&v)
		_, err := e.svc.GrantAward(ctx, v)
		if x, ok := errs.As(err); !ok || x.Code != "billing_award_invalid" {
			t.Errorf("%s：%v", name, err)
		}
	}
	in.Source = domain.AwardBusiness
	wantIs(t, func() error { _, err := e.svc.GrantAward(ctx, in); return err }(), domain.ErrAwardSourceInvalid)
	in.Source, in.Duration = domain.AwardAdmin, "P10Y"
	if _, err := e.svc.GrantAward(ctx, in); err != nil {
		t.Fatalf("10 年整可以：%v", err)
	}
}

func TestAward_StaffIdempotency(t *testing.T) {
	e := newEnv(t)
	in := domain.AwardInput{UserID: newUser(), Level: 1, Duration: "P1M", Source: domain.AwardAdmin, StaffID: newUser(), Reason: "活动补偿", IdempotencyKey: "grant-1"}
	e.users.Live[in.UserID] = true
	first, err := e.svc.GrantAward(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.svc.GrantAward(t.Context(), in)
	if err != nil || again.ID != first.ID || e.cards(in.UserID) != 1 {
		t.Fatalf("重放返回同一授予且不重复发放：%+v %+v %v", first, again, err)
	}
	for name, mutate := range map[string]func(*domain.AwardInput){
		"原因": func(v *domain.AwardInput) { v.Reason = "不同内容" },
		"级别": func(v *domain.AwardInput) { v.Level = 2 },
		"时长": func(v *domain.AwardInput) { v.Duration = "P2M" },
	} {
		v := in
		mutate(&v)
		if _, err := e.svc.GrantAward(t.Context(), v); !errors.Is(err, domain.ErrIdempotencyKeyReused) {
			t.Fatalf("同 Key 换%s = %v", name, err)
		}
	}
}

// 业务模块请求的发放：直接给级别 + 时长，按 grant_id 幂等（比较用户、级别、时长），来源是业务发放、可以收回；事件不合法、
// 级别没登记、时长不合法、用户已注销、同一个 grant_id 内容变了时丢弃不重试（返回 nil）。
func TestGrantRequested(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	user := newUser()
	e.users.Live[user] = true
	ev := events.GrantRequested{GrantID: newUser(), UserID: user, Level: 2, Duration: "P7D", Reason: "签到 7 天"}
	for range 2 {
		if err := e.svc.HandleGrantRequested(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	// 原因不参与幂等比较：重投时原因变了也是同一次发放。
	retried := ev
	retried.Reason = "签到七天"
	if err := e.svc.HandleGrantRequested(ctx, retried); err != nil {
		t.Fatal(err)
	}
	first, _ := page.New(1, 20)
	awards, err := e.svc.Awards(ctx, user, first)
	if err != nil || len(awards.Items) != 1 || awards.Items[0].Source != domain.AwardBusiness || awards.Items[0].Reason != "签到 7 天" ||
		awards.Items[0].Level != 2 || awards.Items[0].Duration != "P7D" || e.level(user) != 2 {
		t.Fatalf("同一个 grant_id 只发一次：%+v %v", awards.Items, err)
	}
	if err := e.svc.RevokeAward(ctx, awards.Items[0].ID, newUser(), "误发"); err != nil {
		t.Fatalf("业务发放可以在后台收回：%v", err)
	}

	gone := newUser()
	for name, bad := range map[string]events.GrantRequested{
		"grant_id 不是 UUID": {GrantID: "x", UserID: user, Level: 1, Duration: "P7D"},
		"级别没登记":            {GrantID: newUser(), UserID: user, Level: 4, Duration: "P7D"},
		"时长超过上限":           {GrantID: newUser(), UserID: user, Level: 1, Duration: "P11Y"},
		"用户不存在或已注销":        {GrantID: newUser(), UserID: gone, Level: 1, Duration: "P7D"},
		"同一个 grant_id 换级别": {GrantID: ev.GrantID, UserID: user, Level: 3, Duration: "P7D"},
		"同一个 grant_id 换时长": {GrantID: ev.GrantID, UserID: user, Level: 2, Duration: "P8D"},
	} {
		if err := e.svc.HandleGrantRequested(ctx, bad); err != nil {
			t.Errorf("%s：丢弃，不交给队列重试：%v", name, err)
		}
	}
	if awards, _ := e.svc.Awards(ctx, user, first); len(awards.Items) != 1 {
		t.Fatalf("不合法的请求不发放：%+v", awards.Items)
	}
}
