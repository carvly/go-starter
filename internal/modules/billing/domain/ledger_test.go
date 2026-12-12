package domain_test

import (
	"testing"
	"time"

	"app.local/internal/modules/billing/events"
)

const day = 24 * time.Hour

// 会员卡入账：立即生效到一个月后；到期时读接口按时间线现算，定时任务重排、补发事件。
func TestMonthCard_StartsNowAndExpires(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(proMonthCard()), 5800)
	user := newUser()
	e.buy(user, l, 1)
	end := time.Date(2026, 2, 15, 10, 0, 0, 0, shanghai)
	if lvl, until := e.level(user), e.planUntil(user); lvl != 2 || !until.Equal(end) {
		t.Fatalf("level = %d until %s", lvl, until)
	}
	if len(e.pub.Events) != 1 || e.pub.Events[0].Level != 2 || e.pub.Events[0].PreviousLevel != 0 || e.pub.Events[0].Version != 1 ||
		e.pub.Events[0].Reason != events.ReasonPurchase {
		t.Fatalf("events = %+v", e.pub.Events)
	}
	e.at(end)
	if lvl := e.level(user); lvl != 0 {
		t.Errorf("到期后级别 = %d", lvl)
	}
	n, err := e.svc.RefreshDueMemberships(ctx)
	if err != nil || n != 1 {
		t.Fatalf("RefreshDueMemberships = %d, %v", n, err)
	}
	last := e.pub.Events[len(e.pub.Events)-1]
	if last.Level != 0 || last.PreviousLevel != 2 || last.Version != 2 || last.Reason != events.ReasonExpired || last.ValidUntil != nil {
		t.Errorf("到期事件 = %+v", last)
	}
	if n, _ := e.svc.RefreshDueMemberships(ctx); n != 0 {
		t.Errorf("处理过的快照不再到期：%d", n)
	}
}

func TestMonthCard_SameLevelChains(t *testing.T) {
	e := newEnv(t)
	l := e.listing(e.product(proMonthCard()), 5800)
	user := newUser()
	e.buy(user, l, 1)
	e.advance(10 * day)
	e.buy(user, l, 1)
	end := time.Date(2026, 3, 15, 10, 0, 0, 0, shanghai)
	if len(e.pub.Events) != 1 {
		t.Errorf("同级续买不改变级别，不发事件：%+v", e.pub.Events)
	}
	if lvl, until := e.level(user), e.planUntil(user); lvl != 2 || !until.Equal(end) {
		t.Fatalf("第二张从第一张结束时开始，到 3 月 15 日：%d %s", lvl, until)
	}
	wantWindows(t, e.cardWindows(user),
		window{2, date(1, 15), date(2, 15)}, window{2, date(2, 15), end})
}

// 更高级别的卡立即生效，当前的卡截断，剩余部分排到它后面（不再并行）；高级别到期后接回原级别的剩余部分。
func TestMonthCard_DifferentLevelsRunInParallel(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	pro := e.listing(e.product(proMonthCard()), 5800)
	maxCard := e.listing(e.product(maxMonthCard()), 9800)
	user := newUser()
	e.buy(user, pro, 2)
	e.advance(10 * day)
	e.buy(user, maxCard, 1)
	if lvl := e.level(user); lvl != 3 {
		t.Fatalf("高级别立即生效：%d", lvl)
	}
	// 旗舰版两个月（1 月 15 日到 3 月 15 日）在 1 月 25 日截断，剩 49 天，排在至尊版（到 2 月 25 日）后面。
	wantWindows(t, e.cardWindows(user),
		window{3, date(1, 25), date(2, 25)}, window{2, date(2, 25), date(2, 25).Add(49 * day)})
	e.at(date(2, 25))
	if _, err := e.svc.RefreshDueMemberships(ctx); err != nil {
		t.Fatal(err)
	}
	last := e.pub.Events[len(e.pub.Events)-1]
	if last.Level != 2 || last.PreviousLevel != 3 || last.Reason != events.ReasonExpired {
		t.Fatalf("至尊版到期后回到旗舰版：%+v", last)
	}
	if lvl := e.level(user); lvl != 2 {
		t.Errorf("level = %d", lvl)
	}
}

func TestSweepDeletedUsers(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.listing(e.product(proMonthCard()), 5800)
	alive, gone := newUser(), newUser()
	e.buy(alive, l, 1)
	e.buy(gone, l, 1)
	e.users.Live[alive] = true
	n, err := e.svc.SweepDeletedUsers(ctx)
	if err != nil || n != 1 {
		t.Fatalf("SweepDeletedUsers = %d, %v", n, err)
	}
	if e.level(gone) != 0 || len(e.store.Terms(gone)) != 0 {
		t.Error("已注销用户的会员数据被删除")
	}
	if e.level(alive) != 2 {
		t.Error("仍然存在的用户不受影响")
	}
	if os, _, _ := e.svc.Orders(ctx, gone, "", 10); len(os) != 1 {
		t.Error("订单是财务记录，保留")
	}
}

// 1 月 31 日买的 1 个月会员卡到 2 月 28 日；续上的卡从 2 月 28 日开始按日历算，首尾相接不留空档。
func TestMonthCard_ChainedCardsLeaveNoGap(t *testing.T) {
	e := newEnv(t)
	l := e.listing(e.product(proMonthCard()), 5800)
	user := newUser()
	e.at(time.Date(2026, 1, 31, 9, 0, 0, 0, shanghai))
	e.buy(user, l, 1)
	e.buy(user, l, 2)
	at := func(m time.Month, d int) time.Time { return time.Date(2026, m, d, 9, 0, 0, 0, shanghai) }
	wantWindows(t, e.cardWindows(user), window{2, at(1, 31), at(2, 28)}, window{2, at(2, 28), at(4, 28)})
}
