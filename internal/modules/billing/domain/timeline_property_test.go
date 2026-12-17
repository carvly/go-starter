package domain_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
)

// refTerm 是参考模型里的一份时长：按小时计（测试的时长都是整天，所在时区没有夏令时，日历和固定时长一致）。
type refTerm struct {
	sourceID  string
	level     int
	order     int
	remaining int
	revoked   bool
}

type refWindow struct {
	level      int
	start, end time.Time
}

// refModel 是独立的参考模型：按小时逐格模拟“时长列表 + 订阅时段”。每一格：有订阅覆盖时卡不走；否则取级别最高、同级最早
// 发放的、还有剩余的时长走一格；正在走的那份没有更高级别的时长时继续走。它不看放置算法，只按规则描述推演。
type refModel struct {
	terms  []*refTerm
	subs   []refWindow
	clock  time.Time
	active *refTerm
	nextID int
}

func (m *refModel) covered(t time.Time) (int, bool) {
	level, ok := 0, false
	for _, w := range m.subs {
		if !t.Before(w.start) && t.Before(w.end) {
			level, ok = max(level, w.level), true
		}
	}
	return level, ok
}

func (m *refModel) pick() *refTerm {
	var best *refTerm
	for _, t := range m.terms {
		if t.revoked || t.remaining == 0 {
			continue
		}
		if best == nil || t.level > best.level || t.level == best.level && t.order < best.order {
			best = t
		}
	}
	if m.active != nil && best != nil && m.active.remaining > 0 && !m.active.revoked && m.active.level == best.level {
		return m.active
	}
	return best
}

// advance 推进到 to，逐小时消耗。
func (m *refModel) advance(to time.Time) {
	for m.clock.Before(to) {
		if _, ok := m.covered(m.clock); ok {
			m.active = nil
		} else if t := m.pick(); t != nil {
			t.remaining--
			m.active = t
		} else {
			m.active = nil
		}
		m.clock = m.clock.Add(time.Hour)
	}
}

// level 是 now 的级别：有订阅覆盖时是订阅的级别，否则是接下来要走的时长的级别。
func (m *refModel) level() int {
	if level, ok := m.covered(m.clock); ok {
		return level
	}
	if t := m.pick(); t != nil {
		return t.level
	}
	return 0
}

// refSub 是参考模型里的一条订阅（本人购买的 L2 自动续费订阅，一条订阅链）：状态、当前交易的周期结束、宽限期结束，以及它在
// refModel.subs 里当前的访问时段。
type refSub struct {
	status     domain.SubscriptionStatus
	tx         domain.StoreTransaction
	end, grace time.Time
	win        int
	n          int
}

// holds 是判断函数里的“有订阅”：active、grace、on_hold。
func (r *refSub) holds() bool {
	return r.status == domain.SubscriptionActive || r.status == domain.SubscriptionGrace || r.status == domain.SubscriptionOnHold
}

// cardVerdict 是参考模型对会员卡、兑换码（想要 level 级）的判断：有订阅拒绝（不论是否自动续费），想要的级别低于现在的拒绝。
func (m *refModel) cardVerdict(sub *refSub, level int) error {
	switch {
	case sub.holds() && sub.status == domain.SubscriptionOnHold:
		return domain.ErrSubscriptionOnHold
	case sub.holds():
		return domain.ErrSubscriptionActive
	case level < m.level():
		return domain.ErrPlanChangeUnsupported
	}
	return nil
}

// trialVerdict 是参考模型对免费试用的判断：有订阅拒绝；领过的拒绝；现在有会员的拒绝。
func (m *refModel) trialVerdict(sub *refSub, used bool) error {
	switch {
	case sub.holds() && sub.status == domain.SubscriptionOnHold:
		return domain.ErrSubscriptionOnHold
	case sub.holds():
		return domain.ErrSubscriptionActive
	case used:
		return domain.ErrTrialUsed
	case m.level() > 0:
		return domain.ErrTrialUnavailable
	}
	return nil
}

// wantVerdict 断言实现的判断与参考模型一致：都通过，或都以同一个错误拒绝。
func wantVerdict(t *testing.T, step int, what string, got, want error) {
	t.Helper()
	if want == nil && got != nil || want != nil && !errors.Is(got, want) {
		t.Fatalf("step %d %s：实现 %v，参考模型 %v", step, what, got, want)
	}
}

// 参考模型的属性测试：随机操作序列（买卡、领试用、兑换、员工发放、收回、全额 / 部分退款、订阅开通（含首次同步晚到）/ 续费 /
// 续费晚到 / 宽限 / 账单重试（on_hold）/ 恢复 / 过期 / 撤销 / 反转 / 关闭与打开自动续费，订阅都经 ApplyStoreState 的真实投影、
// 时间推进），用户发起的（买卡、领试用、兑换）先断言判断与参考模型一致（有订阅时被拒），每步断言：级别等于参考模型；每份
// 时长的剩余等于参考模型（不变量 3：已用 + 剩余 = 原始）；没收回的时长各段时段长之和等于原始；从现在起至多一份卡时段覆盖任一
// 时刻、卡不与覆盖现在的订阅重叠（不变量 1、4）；快照等于现算；同一时刻再重排不写库。
func TestTimeline_MatchesReferenceModel(t *testing.T) {
	for seed := range uint64(40) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { runReferenceModel(t, seed) })
	}
}

func runReferenceModel(t *testing.T, seed uint64) {
	rng := rand.New(rand.NewPCG(seed, 7))
	e := newMemberEnv(t)
	e.at(time.Date(2026, 1, 15, 0, 0, 0, 0, shanghai))
	user := newUser()
	cards := map[int]*domain.Listing{}
	for level := 1; level <= 3; level++ {
		p := e.product(domain.Product{Code: fmt.Sprintf("card_%d", level), Kind: domain.ProductMembershipCard, Title: "卡", Level: level, Duration: "P2D"})
		cards[level] = e.env.listing(p, 1000)
	}
	e.trial(1, "P1D")
	_, codes, err := e.svc.CreateRedeemBatch(t.Context(), domain.RedeemBatchInput{Name: "活动", Purpose: domain.RedeemCampaign, Level: 2,
		Duration: "P2D", CodeCount: 60, StaffID: newUser()})
	if err != nil {
		t.Fatal(err)
	}
	m := &refModel{clock: e.clock}
	sub := &refSub{win: -1}
	trialUsed := false
	orders := map[string]*domain.Order{}
	refunded := map[string]int64{}
	awards := map[string]bool{}
	add := func(sourceID string, level, hours int) {
		m.nextID++
		m.terms = append(m.terms, &refTerm{sourceID: sourceID, level: level, order: m.nextID, remaining: hours})
	}
	find := func(sourceID string) *refTerm {
		for _, t := range m.terms {
			if t.sourceID == sourceID {
				return t
			}
		}
		return nil
	}
	hours := func(lo, hi int) time.Duration { return time.Duration(lo+rng.IntN(hi-lo+1)) * time.Hour }
	// syncSub 把订阅的当前交易按商店此刻的状态同步进来（History 页带上当前交易）。商店每次同步的签名时刻不同，所以先推进
	// 一小时（参考模型同步推演）。
	syncSub := func(status domain.SubscriptionStatus, autoRenew bool) {
		tx := sub.tx
		tx.SignedDate = e.clock
		snap := e.snapshot(tx, status)
		snap.Renewal.AutoRenew, snap.ObservedAt, snap.Renewal.SignedDate = autoRenew, e.clock, e.clock
		if status == domain.SubscriptionGrace {
			grace := sub.grace
			snap.Renewal.GraceUntil = &grace
		}
		e.apply(user, snap, &domain.StoreHistoryPage{Transactions: []domain.StoreTransaction{tx}}, nil)
		sub.status = status
	}
	newTx := func(start, end time.Time) {
		sub.n++
		sub.tx = e.subTx("orig-p", fmt.Sprintf("t%d", sub.n), 2, domain.OwnershipPurchased, start, end)
		sub.end = end
	}
	openWindow := func(start, end time.Time) {
		if end.After(start) {
			m.subs = append(m.subs, refWindow{2, start, end})
			sub.win = len(m.subs) - 1
		}
	}
	setEnd := func(end time.Time) {
		if sub.win >= 0 {
			m.subs[sub.win].end = end
		}
	}
	for step := range 150 {
		op := rng.IntN(13)
		desc := ""
		switch op {
		case 0, 1: // 买卡
			level, qty := 1+rng.IntN(3), int64(1+rng.IntN(2))
			o, err := e.svc.CreateOrder(t.Context(), user, domain.CreateOrderInput{ListingID: cards[level].ID, Quantity: qty, IdempotencyKey: newUser(), Client: webClient})
			wantVerdict(t, step, fmt.Sprintf("买 L%d", level), err, m.cardVerdict(sub, level))
			if err != nil {
				desc = fmt.Sprintf("买 L%d 被拒", level)
				break
			}
			e.payOrder(o)
			orders[o.ID] = o
			add(o.ID, level, int(qty)*48)
			desc = fmt.Sprintf("买 L%d×%d", level, qty)
		case 2: // 员工、业务发放：不拒绝
			level, days := 1+rng.IntN(3), 1+rng.IntN(3)
			a := e.award(user, level, fmt.Sprintf("P%dD", days))
			awards[a.ID] = true
			add(a.ID, level, days*24)
			desc = fmt.Sprintf("发放 L%d %d 天", level, days)
		case 3: // 领免费试用（L1 一天）
			a, err := e.svc.StartTrial(t.Context(), user, webClient)
			wantVerdict(t, step, "领试用", err, m.trialVerdict(sub, trialUsed))
			if err == nil {
				trialUsed = true
				add(a.ID, 1, 24)
			}
			desc = "领试用"
		case 4: // 兑换（L2 两天）
			code := codes[0]
			a, err := e.svc.Redeem(t.Context(), user, code, webClient)
			wantVerdict(t, step, "兑换", err, m.cardVerdict(sub, 2))
			if err == nil {
				codes = codes[1:]
				add(a.ID, 2, 48)
			}
			desc = "兑换"
		case 5: // 收回授予
			for id := range awards {
				rt := find(id)
				err := e.svc.RevokeAward(t.Context(), id, newUser(), "发错了")
				if rt.remaining == 0 {
					wantVerdict(t, step, "收回用完的授予", err, domain.ErrAwardUsedUp)
					desc = "收回用完的授予被拒"
				} else {
					wantVerdict(t, step, "收回授予", err, nil)
					rt.revoked = true
					desc = "收回授予"
				}
				delete(awards, id)
				break
			}
		case 6: // 退款：全额收回，部分只退钱
			for id, o := range orders {
				if rng.IntN(2) == 0 && refunded[id] == 0 {
					e.refund(o, 100, 0)
					refunded[id] = 100
					desc = "部分退款"
				} else {
					e.refund(o, o.AmountCents-refunded[id], refunded[id])
					find(id).revoked = true
					delete(orders, id)
					desc = "全额退款"
				}
				break
			}
		case 7, 8, 9: // 订阅：按现在的状态随机走一步，经 ApplyStoreState 投影
			e.advance(time.Hour)
			m.advance(e.clock)
			now := e.clock
			r := rng.IntN(4)
			switch {
			case !sub.holds() && sub.status != domain.SubscriptionRevoked || sub.status == domain.SubscriptionRevoked && r < 2:
				// 开通（首次同步可能晚到，周期从过去开始；同一条订阅链上不早于上一笔交易的开始）
				start := now.Add(-time.Duration(rng.IntN(3)) * time.Hour)
				if sub.n > 0 && start.Before(sub.tx.PurchaseDate) {
					start = sub.tx.PurchaseDate
				}
				newTx(start, now.Add(hours(6, 40)))
				syncSub(domain.SubscriptionActive, true)
				openWindow(start, sub.end)
				desc = "订阅开通"
			case sub.status == domain.SubscriptionRevoked:
				// 撤销被反转：从现在恢复到原来的周期结束
				syncSub(domain.SubscriptionActive, true)
				openWindow(now, sub.end)
				desc = "撤销反转"
			case sub.status == domain.SubscriptionActive && now.Before(sub.end):
				switch {
				case r == 0 && sub.end.Sub(now) <= 2*time.Hour: // 按时续费：商店在周期结束前不久续费
					newTx(sub.end, sub.end.Add(hours(6, 40)))
					syncSub(domain.SubscriptionActive, true)
					setEnd(sub.end)
					desc = "续费"
				case r == 1: // 关闭或打开自动续费
					syncSub(domain.SubscriptionActive, rng.IntN(2) == 0)
					desc = "切换自动续费"
				case r == 2 && !now.Before(sub.tx.PurchaseDate): // 撤销（退款）：只撤销已经开始的交易
					syncSub(domain.SubscriptionRevoked, false)
					setEnd(now)
					desc = "撤销"
				default:
					desc = "订阅无变化"
				}
			case sub.status == domain.SubscriptionActive:
				// 访问已结束、还没同步到续费
				switch r {
				case 0: // 续费晚到：周期从原来的结束接上
					newTx(sub.end, now.Add(hours(6, 40)))
					syncSub(domain.SubscriptionActive, true)
					setEnd(sub.end)
					desc = "续费晚到"
				case 1: // 进入宽限期
					sub.grace = now.Add(hours(6, 30))
					syncSub(domain.SubscriptionGrace, true)
					setEnd(sub.grace)
					desc = "宽限期"
				case 2:
					syncSub(domain.SubscriptionOnHold, true)
					desc = "账单重试"
				default:
					syncSub(domain.SubscriptionExpired, false)
					desc = "过期"
				}
			case sub.status == domain.SubscriptionGrace:
				switch {
				case r == 0 && now.Before(sub.grace): // 宽限期内扣款成功：周期从原来的结束接上
					newTx(sub.end, now.Add(hours(6, 40)))
					syncSub(domain.SubscriptionActive, true)
					setEnd(sub.end)
					desc = "宽限期内恢复"
				case r < 3:
					syncSub(domain.SubscriptionOnHold, true)
					if now.Before(sub.grace) {
						setEnd(now)
					}
					desc = "宽限期后账单重试"
				default:
					syncSub(domain.SubscriptionExpired, false)
					if now.Before(sub.grace) {
						setEnd(now)
					}
					desc = "宽限期后过期"
				}
			case sub.status == domain.SubscriptionOnHold:
				if r < 2 { // 账单重试成功：新周期从现在开始
					newTx(now, now.Add(hours(6, 40)))
					syncSub(domain.SubscriptionActive, true)
					openWindow(now, sub.end)
					desc = "账单重试后恢复"
				} else {
					syncSub(domain.SubscriptionExpired, false)
					desc = "账单重试后过期"
				}
			}
		default: // 时间推进
			hours := 1 + rng.IntN(30)
			e.advance(time.Duration(hours) * time.Hour)
			if rng.IntN(2) == 0 {
				if _, err := e.svc.RefreshDueMemberships(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			desc = fmt.Sprintf("推进 %d 小时", hours)
		}
		m.advance(e.clock)
		checkTimeline(t, e.env, m, user, fmt.Sprintf("step %d %s", step, desc))
	}
}

func checkTimeline(t *testing.T, e *env, m *refModel, user, step string) {
	t.Helper()
	now := e.clock
	if got, want := e.level(user), m.level(); got != want {
		t.Fatalf("%s：级别 %d，参考模型 %d", step, got, want)
	}
	// 重排一次（与 sweep 相同），之后快照等于现算；同一时刻再重排不写库。
	if err := e.svc.Rearrange(t.Context(), user); err != nil {
		t.Fatal(err)
	}
	if st := e.store.StoredState(user); st == nil || st.Level != m.level() {
		t.Fatalf("%s：快照 %+v，现算 %d", step, st, m.level())
	}
	segWrites, stateWrites, changes := e.store.SegmentWrites, e.store.StateWrites, len(e.store.Changes())
	if err := e.svc.Rearrange(t.Context(), user); err != nil {
		t.Fatal(err)
	}
	if e.store.SegmentWrites != segWrites || e.store.StateWrites != stateWrites || len(e.store.Changes()) != changes {
		t.Fatalf("%s：同一时刻再重排写了库", step)
	}

	segs := e.store.UserSegments(user)
	terms := e.store.Terms(user)
	// 不变量 3：每份时长的剩余等于参考模型。
	for _, rt := range m.terms {
		var term *domain.Term
		for _, x := range terms {
			if x.SourceID == rt.sourceID {
				term = x
			}
		}
		if term == nil {
			t.Fatalf("%s：没有时长 %s", step, rt.sourceID)
		}
		got := leftOf(t, step, term, segs, now)
		want := time.Duration(rt.remaining) * time.Hour
		if rt.revoked {
			want = 0
		}
		if got != want {
			t.Fatalf("%s：时长 L%d 剩余 %s，参考模型 %s", step, rt.level, got, want)
		}
	}
	// 不变量 1、4：从现在起卡时段互不重叠，也不与覆盖现在的订阅重叠。
	var cards []*domain.Segment
	for _, s := range segs {
		if s.TermID != "" && s.EndsAt.After(now) {
			cards = append(cards, s)
		}
	}
	slices.SortFunc(cards, func(a, b *domain.Segment) int { return a.StartsAt.Compare(b.StartsAt) })
	for i := 1; i < len(cards); i++ {
		if cards[i].StartsAt.Before(cards[i-1].EndsAt) {
			t.Fatalf("%s：卡时段重叠：%+v %+v", step, cards[i-1], cards[i])
		}
	}
	if _, ok := m.covered(now); ok {
		end := now
		for _, w := range m.subs {
			if !now.Before(w.start) && now.Before(w.end) && w.end.After(end) {
				end = w.end
			}
		}
		for _, c := range cards {
			if c.StartsAt.Before(end) {
				t.Fatalf("%s：卡 %+v 与覆盖现在的订阅（到 %s）重叠", step, c, end)
			}
		}
	}
}

// leftOf 是一份时长在 now 的剩余，只看时段：收回的为 0；生效中的取时段结束 − now；排队的取还没开始的那段的长度；没有时段的
// 取原始时长；用完的为 0。同时检查不变量 3：没收回、有过时段的时长，各段时段长之和 = 原始（第一段的起点按日历加件数 × 时长，
// 测试只用整天、时区没有夏令时）。
func leftOf(t *testing.T, step string, term *domain.Term, segs []*domain.Segment, now time.Time) time.Duration {
	t.Helper()
	if term.RevokedAt != nil {
		return 0
	}
	d, _ := domain.ParsePeriod(term.Duration)
	original := time.Duration(d.Days*24*int(term.Count)) * time.Hour
	var started, pending *domain.Segment
	var total time.Duration
	for _, s := range segs {
		if s.TermID != term.ID {
			continue
		}
		total += s.EndsAt.Sub(s.StartsAt)
		switch {
		case !s.StartsAt.Before(now):
			pending = s
		case started == nil || s.StartsAt.After(started.StartsAt):
			started = s
		}
	}
	if (started != nil || pending != nil) && total != original {
		t.Fatalf("%s：时长 L%d 各段之和 %s 不等于原始 %s", step, term.Level, total, original)
	}
	switch {
	case started != nil && started.EndsAt.After(now):
		return started.EndsAt.Sub(now)
	case pending != nil:
		return pending.EndsAt.Sub(pending.StartsAt)
	case started == nil:
		return original
	}
	return 0
}
