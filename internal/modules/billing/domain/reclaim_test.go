package domain_test

import (
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/events"
)

// refund 按一次成功的退款处理订单的时长：amount 是这次退的金额，refunded 是之前已经退过的。
func (e *env) refund(o *domain.Order, amount, refunded int64) {
	e.t.Helper()
	if err := e.svc.ReclaimOrder(e.t.Context(), o.ID, amount, o.AmountCents-refunded); err != nil {
		e.t.Fatalf("ReclaimOrder: %v", err)
	}
}

// planUntil 是现在的级别保持到什么时候。
func (e *env) planUntil(user string) time.Time {
	e.t.Helper()
	m, err := e.svc.Membership(e.t.Context(), user)
	if err != nil {
		e.t.Fatal(err)
	}
	if m.ValidUntil == nil {
		e.t.Fatalf("没有会员：%+v", m)
	}
	return *m.ValidUntil
}

func date(month time.Month, d int) time.Time { return time.Date(2026, month, d, 10, 0, 0, 0, shanghai) }

// 全额退掉正在用的卡：截到现在；后面还没开始的卡从现在接上，不留空档。
func TestReclaim_FullRefundMovesLaterCardsForward(t *testing.T) {
	e := newEnv(t)
	l := e.listing(e.product(proMonthCard()), 5800)
	user := newUser()
	first := e.buy(user, l, 1)
	e.buy(user, l, 2)
	if got := e.planUntil(user); !got.Equal(date(4, 15)) {
		t.Fatalf("三个月首尾相接到 4 月 15 日：%s", got)
	}
	e.advance(10 * day)
	events0 := len(e.pub.Events)

	e.refund(first, first.AmountCents, 0)
	if lvl, until := e.level(user), e.planUntil(user); lvl != 2 || !until.Equal(date(3, 25)) {
		t.Fatalf("后面的两个月从现在（1 月 25 日）开始，到 3 月 25 日：%d %s", lvl, until)
	}
	if len(e.pub.Events) != events0 {
		t.Errorf("级别没变，不发事件：%+v", e.pub.Events[events0:])
	}
	e.at(date(3, 25))
	if lvl := e.level(user); lvl != 0 {
		t.Errorf("3 月 25 日之后没有会员：%d", lvl)
	}
}

// 退掉一张还没开始的卡：删除它的时段，排在它后面的卡前移，正在用的卡不受影响。
func TestReclaim_PendingCardRefunded(t *testing.T) {
	e := newEnv(t)
	l := e.listing(e.product(proMonthCard()), 5800)
	user := newUser()
	e.buy(user, l, 1)
	second := e.buy(user, l, 1)
	e.buy(user, l, 1)
	e.advance(10 * day)

	e.refund(second, second.AmountCents, 0)
	if until := e.planUntil(user); !until.Equal(date(3, 15)) {
		t.Fatalf("第三张接在第一张后面，到 3 月 15 日：%s", until)
	}
	wantWindows(t, e.cardWindows(user),
		window{2, date(1, 15), date(2, 15)}, window{2, date(2, 15), date(3, 15)})
}

// 高级别的卡收回后，低级别的剩余部分从现在接回，发布原因为 refund 的事件。
func TestReclaim_HigherTierRevokedFallsBack(t *testing.T) {
	e := newEnv(t)
	pro := e.listing(e.product(proMonthCard()), 5800)
	maxCard := e.listing(e.product(maxMonthCard()), 9800)
	user := newUser()
	e.buy(user, pro, 1)
	e.advance(5 * day)
	m := e.buy(user, maxCard, 1)
	e.advance(day)

	e.refund(m, m.AmountCents, 0)
	if lvl := e.level(user); lvl != 2 {
		t.Fatalf("收回至尊版后回到旗舰版：%d", lvl)
	}
	last := e.pub.Events[len(e.pub.Events)-1]
	if last.Level != 2 || last.PreviousLevel != 3 || last.Reason != events.ReasonRefund {
		t.Fatalf("事件 = %+v", last)
	}
	// 旗舰版在 1 月 20 日被截断（还剩 26 天），收回至尊版后从现在（1 月 21 日）接回剩余的 26 天。
	now := date(1, 21)
	wantWindows(t, e.cardWindows(user), window{2, now, now.Add(26 * day)})
}

// 部分退款只退钱，不动时长；之后累计退完时收回。
func TestReclaim_PartialRefund(t *testing.T) {
	e := newEnv(t)
	l := e.listing(e.product(proMonthCard()), 5800)
	user := newUser()
	o := e.buy(user, l, 1)
	e.refund(o, 1000, 0)
	if lvl := e.level(user); lvl != 2 || !e.delivered(o) {
		t.Fatalf("部分退款不收回：%d", lvl)
	}
	e.refund(o, 4800, 1000)
	if lvl := e.level(user); lvl != 0 || e.delivered(o) {
		t.Fatalf("累计全额后收回：%d", lvl)
	}
}
