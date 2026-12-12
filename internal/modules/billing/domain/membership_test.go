package domain_test

import (
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
)

// memberEnv 是同时有我方支付（微信支付，卖会员卡）和商店（Apple，卖订阅）的环境，订阅按商店同步（ApplyStoreState）投影。
type memberEnv struct {
	*subscriptionEnv
	cards map[int]*domain.Listing
	subs  map[int]string
}

func newMemberEnv(t *testing.T) *memberEnv {
	s := newSubscriptionEnv(t)
	s.withChannels(domain.NewChannels([]domain.Channel{s.pay, s.store}, []string{"wechatpay", "apple"}))
	e := &memberEnv{subscriptionEnv: s, cards: map[int]*domain.Listing{}, subs: map[int]string{2: "pro.monthly"}}
	for level, p := range map[int]domain.Product{1: basicMonthCard(), 2: proMonthCard(), 3: maxMonthCard()} {
		e.cards[level] = e.env.listing(e.product(p), int64(1000*level))
	}
	for _, level := range []int{1, 3} {
		ref := []string{"", "basic.monthly", "", "max.monthly"}[level]
		p := e.product(domain.Product{Code: "sub_" + ref[:3], Kind: domain.ProductSubscription, Title: "订阅", Level: level})
		if err := e.svc.CreateListing(t.Context(), &domain.Listing{ProductID: p.ID, Channel: "apple", ChannelApp: "com.example.app",
			ExternalRef: map[string]string{"productId": ref}, PriceSource: domain.PriceChannel, Status: domain.ListingActive}); err != nil {
			t.Fatal(err)
		}
		e.subs[level] = ref
	}
	return e
}

// subTx 是 level 级订阅的一笔交易：original 区分不同的订阅链（本人、家庭共享、另一个 Apple ID）。
func (e *memberEnv) subTx(original, id string, level int, ownership domain.Ownership, start, end time.Time) domain.StoreTransaction {
	tx := e.transaction(id, start, end)
	tx.OriginalTransactionID, tx.ProductRef, tx.Ownership, tx.SignedDate = original, e.subs[level], ownership, e.clock
	return tx
}

// sync 把一条订阅链按商店此刻的状态同步进来。
func (e *memberEnv) sync(user string, tx domain.StoreTransaction, status domain.SubscriptionStatus, autoRenew bool) {
	e.t.Helper()
	tx.SignedDate = e.clock
	snap := e.snapshot(tx, status)
	snap.Renewal.AutoRenew, snap.ObservedAt, snap.Renewal.SignedDate = autoRenew, e.clock, e.clock
	e.apply(user, snap, nil, nil)
}

func (e *memberEnv) buyCard(user string, level int, qty int64) (*domain.Order, error) {
	e.t.Helper()
	o, err := e.svc.CreateOrder(e.t.Context(), user, domain.CreateOrderInput{ListingID: e.cards[level].ID, Quantity: qty, IdempotencyKey: newUser(), Client: webClient})
	if err != nil {
		return nil, err
	}
	e.payOrder(o)
	return o, nil
}

func (e *memberEnv) mustBuyCard(user string, level int, qty int64) *domain.Order {
	e.t.Helper()
	o, err := e.buyCard(user, level, qty)
	if err != nil {
		e.t.Fatalf("买 L%d：%v", level, err)
	}
	return o
}

// 现有缺陷的失败测试：有同级卡时订阅出现（本人 iOS 订阅、家庭共享），卡截断、剩余排到订阅之后（旧代码让两者重叠）。
func TestMembership_SubscriptionAppearsCutsSameLevelCard(t *testing.T) {
	for _, ownership := range []domain.Ownership{domain.OwnershipPurchased, domain.OwnershipFamilyShared} {
		t.Run(string(ownership), func(t *testing.T) {
			e := newMemberEnv(t)
			user := newUser()
			e.mustBuyCard(user, 2, 1)
			e.advance(10 * day)
			subEnd := e.clock.AddDate(0, 1, 0)
			e.sync(user, e.subTx("orig-1", "t1", 2, ownership, e.clock, subEnd), domain.SubscriptionActive, true)
			// 卡 1 月 15 日到 2 月 15 日，1 月 25 日截断，剩 21 天排到订阅结束之后。
			wantWindows(t, e.cardWindows(user), window{2, subEnd, subEnd.Add(21 * day)})
			if lvl := e.level(user); lvl != 2 {
				t.Fatalf("level = %d", lvl)
			}
		})
	}
}

// 1 月 31 日买的月卡排在年卡后面：时长按放置起点算日历上的一个月，放到 2 月。
func TestMembership_MonthCardAfterYearCardEndsInFebruary(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	e.at(time.Date(2026, 1, 31, 9, 0, 0, 0, shanghai))
	year := e.env.listing(e.product(domain.Product{Code: "pro_year", Kind: domain.ProductMembershipCard, Title: "年卡", Level: 2, Duration: "P1Y"}), 9800)
	e.buy(user, year, 1)
	e.mustBuyCard(user, 2, 1)
	at := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 9, 0, 0, 0, shanghai) }
	wantWindows(t, e.cardWindows(user), window{2, at(2026, 1, 31), at(2027, 1, 31)}, window{2, at(2027, 1, 31), at(2027, 2, 28)})
}

// 订阅期间不能买卡（不论是否自动续费）：关闭自动续费后仍拒绝，堵住“关闭自动续费、买卡、再打开”的口子。
func TestMembership_AutoRenewOffStillBlocksCards(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	tx := e.subTx("orig-1", "t1", 2, domain.OwnershipPurchased, e.clock, e.clock.AddDate(0, 1, 0))
	e.sync(user, tx, domain.SubscriptionActive, true)
	e.advance(time.Hour)
	e.sync(user, tx, domain.SubscriptionActive, false)
	_, err := e.buyCard(user, 3, 1)
	wantIs(t, err, domain.ErrSubscriptionActive)
	if it := e.offerFor(user, e.cards[2]); it.Ineligible != domain.ErrSubscriptionActive {
		t.Fatalf("商品列表同样标为不能买：%+v", it)
	}
}

// on_hold：买卡被拒（subscription_on_hold）；排在订阅后面的卡从现在接上；恢复后订阅重新覆盖现在，卡截断让位。
func TestMembership_OnHoldQueuedCardStartsAndYieldsOnRecovery(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	end := e.clock.AddDate(0, 1, 0)
	tx := e.subTx("orig-1", "t1", 2, domain.OwnershipPurchased, e.clock, end)
	e.sync(user, tx, domain.SubscriptionActive, true)
	e.award(user, 3, "P10D")
	wantWindows(t, e.cardWindows(user), window{3, end, end.Add(10 * day)})

	e.at(end.Add(time.Hour))
	e.sync(user, tx, domain.SubscriptionOnHold, true)
	_, err := e.buyCard(user, 3, 1)
	wantIs(t, err, domain.ErrSubscriptionOnHold)
	if lvl := e.level(user); lvl != 3 {
		t.Fatalf("排在订阅后面的卡接上：%d", lvl)
	}
	// 卡在发放时就放在订阅访问结束之后；on_hold 同步时这一段已经开始，不改。
	if cardStart := e.cardWindows(user)[0].start; !cardStart.Equal(end) {
		t.Fatalf("卡从访问结束接上：%s", cardStart)
	}

	e.advance(2 * day)
	renewed := e.subTx("orig-1", "t2", 2, domain.OwnershipPurchased, e.clock, e.clock.AddDate(0, 1, 0))
	e.apply(user, func() domain.StoreSnapshot {
		s := e.snapshot(renewed, domain.SubscriptionActive)
		s.ObservedAt, s.Renewal.SignedDate = e.clock, e.clock
		return s
	}(), &domain.StoreHistoryPage{Transactions: []domain.StoreTransaction{renewed}}, nil)
	if lvl := e.level(user); lvl != 2 {
		t.Fatalf("恢复后订阅重新覆盖现在：%d", lvl)
	}
	ws := e.cardWindows(user)
	if len(ws) != 1 || ws[0].level != 3 || !ws[0].start.Equal(*renewed.ExpiresDate) {
		t.Fatalf("卡截断、剩余排到订阅之后：%v", ws)
	}
}

// 访问结束、续费同步晚到：排队的卡先接上一段；续费到达后订阅覆盖现在，卡从现在让位，已经过去的部分不改。
func TestMembership_LateRenewalCardYieldsFromNow(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	end := e.clock.AddDate(0, 1, 0)
	tx := e.subTx("orig-1", "t1", 2, domain.OwnershipPurchased, e.clock, end)
	e.sync(user, tx, domain.SubscriptionActive, true)
	e.award(user, 2, "P10D")
	e.at(end.Add(5 * time.Minute))
	if _, err := e.svc.RefreshDueMemberships(t.Context()); err != nil {
		t.Fatal(err)
	}
	renewed := e.subTx("orig-1", "t2", 2, domain.OwnershipPurchased, end, end.AddDate(0, 1, 0))
	snap := e.snapshot(renewed, domain.SubscriptionActive)
	snap.ObservedAt, snap.Renewal.SignedDate = e.clock, e.clock
	e.apply(user, snap, &domain.StoreHistoryPage{Transactions: []domain.StoreTransaction{renewed}}, nil)
	var past, queued []*domain.Segment
	for _, s := range e.env.store.UserSegments(user) {
		if s.TermID == "" {
			continue
		}
		if s.StartsAt.Before(e.clock) {
			past = append(past, s)
		} else {
			queued = append(queued, s)
		}
	}
	if len(past) != 1 || !past[0].StartsAt.Equal(end) || !past[0].EndsAt.Equal(e.clock) {
		t.Fatalf("已经过去的 5 分钟不改：%+v", past)
	}
	if len(queued) != 1 || !queued[0].StartsAt.Equal(*renewed.ExpiresDate) || queued[0].EndsAt.Sub(queued[0].StartsAt) != 10*day-5*time.Minute {
		t.Fatalf("剩余排到续费之后：%+v", queued)
	}
	cut := 0
	for _, c := range e.env.store.Changes() {
		if c.Kind == domain.ChangeCut {
			cut++
		}
	}
	if cut != 1 {
		t.Fatalf("让位多一条截断记录：%d", cut)
	}
}

// 首次同步晚到：订阅时段从过去开始，与已经过去的卡时段重叠；卡只从现在截断。
func TestMembership_LateFirstSyncCutsCardOnlyFromNow(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	start := e.clock
	e.mustBuyCard(user, 2, 1)
	e.advance(10 * day)
	subStart := start.Add(2 * day)
	e.sync(user, e.subTx("orig-1", "t1", 2, domain.OwnershipPurchased, subStart, subStart.AddDate(0, 1, 0)), domain.SubscriptionActive, true)
	var first *domain.Segment
	for _, s := range e.env.store.UserSegments(user) {
		if s.TermID != "" && s.StartsAt.Equal(start) {
			first = s
		}
	}
	if first == nil || !first.EndsAt.Equal(e.clock) {
		t.Fatalf("卡只从现在截断，过去的部分不改：%+v", first)
	}
}

// 本人 L1 订阅加家庭共享 L2 订阅并存（由商店决定，不移动），再员工发放 L1、L2、L3：都排在最晚的订阅访问结束之后，级别从高到低。
func TestMembership_TwoSubscriptionsThenAwards(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	ownEnd, familyEnd := e.clock.AddDate(0, 1, 0), e.clock.AddDate(0, 2, 0)
	e.sync(user, e.subTx("own", "t-own", 1, domain.OwnershipPurchased, e.clock, ownEnd), domain.SubscriptionActive, true)
	e.sync(user, e.subTx("family", "t-family", 2, domain.OwnershipFamilyShared, e.clock, familyEnd), domain.SubscriptionActive, true)
	if lvl := e.level(user); lvl != 2 {
		t.Fatalf("订阅之间的重叠取最高：%d", lvl)
	}
	e.award(user, 1, "P1D")
	e.award(user, 2, "P1D")
	e.award(user, 3, "P1D")
	wantWindows(t, e.cardWindows(user),
		window{3, familyEnd, familyEnd.Add(day)}, window{2, familyEnd.Add(day), familyEnd.Add(2 * day)}, window{1, familyEnd.Add(2 * day), familyEnd.Add(3 * day)})
}

// L3 卡生效时家庭共享 L1 订阅出现：卡截断，排到订阅之后；订阅期间是较低的级别。
func TestMembership_FamilyLowerSubscriptionCutsHigherCard(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	e.mustBuyCard(user, 3, 1)
	e.advance(day)
	end := e.clock.AddDate(0, 1, 0)
	e.sync(user, e.subTx("family", "t-family", 1, domain.OwnershipFamilyShared, e.clock, end), domain.SubscriptionActive, true)
	if lvl := e.level(user); lvl != 1 {
		t.Fatalf("订阅期间是家庭共享的级别：%d", lvl)
	}
	wantWindows(t, e.cardWindows(user), window{3, end, end.Add(30 * day)})
}

// 订阅续费：排队的卡跟着后移，剩余量不变、不产生变动记录。
func TestMembership_RenewalMovesQueuedCardsWithoutRecords(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	end := e.clock.AddDate(0, 1, 0)
	tx := e.subTx("orig-1", "t1", 2, domain.OwnershipPurchased, e.clock, end)
	e.sync(user, tx, domain.SubscriptionActive, true)
	e.award(user, 2, "P7D")
	records := len(e.env.store.Changes())
	e.at(end.Add(-day))
	renewed := e.subTx("orig-1", "t2", 2, domain.OwnershipPurchased, end, end.AddDate(0, 1, 0))
	snap := e.snapshot(renewed, domain.SubscriptionActive)
	snap.ObservedAt, snap.Renewal.SignedDate = e.clock, e.clock
	e.apply(user, snap, &domain.StoreHistoryPage{Transactions: []domain.StoreTransaction{renewed}}, nil)
	wantWindows(t, e.cardWindows(user), window{2, *renewed.ExpiresDate, renewed.ExpiresDate.Add(7 * day)})
	if got := len(e.env.store.Changes()); got != records {
		t.Fatalf("排队的卡后移不写变动记录：%d → %d", records, got)
	}
}

// 下单后、付款前订阅出现：入账时用同一个判断重查，不通过就不发放，系统全额退款。
func TestMembership_SubscriptionBeforePaymentIsUndeliverable(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	o := e.order(user, e.cards[2], 1)
	e.sync(user, e.subTx("orig-1", "t1", 2, domain.OwnershipPurchased, e.clock, e.clock.AddDate(0, 1, 0)), domain.SubscriptionActive, true)
	if err := e.svc.ConfirmPayment(t.Context(), "wechatpay", o.ID, e.paidBy(o, "txn-late")); err != nil {
		t.Fatal(err)
	}
	if got := e.paidOrder(o); got.Fulfillment != domain.FulfillmentUndeliverable || e.delivered(o) {
		t.Fatalf("入账但不发放：%+v", got)
	}
	if err := e.processRefunds(); err != nil {
		t.Fatal(err)
	}
	if rs := e.env.store.Refunds(); len(rs) != 1 || rs[0].Initiator != domain.RefundBySystem {
		t.Fatalf("系统全额退款：%+v", rs)
	}
}

// 关闭自动续费、再打开：卡的位置不变（都在访问结束之后）。
func TestMembership_AutoRenewToggleKeepsCardPosition(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	end := e.clock.AddDate(0, 1, 0)
	tx := e.subTx("orig-1", "t1", 2, domain.OwnershipPurchased, e.clock, end)
	e.sync(user, tx, domain.SubscriptionActive, true)
	e.award(user, 1, "P7D")
	want := window{1, end, end.Add(7 * day)}
	for _, on := range []bool{false, true} {
		e.advance(time.Hour)
		e.sync(user, tx, domain.SubscriptionActive, on)
		wantWindows(t, e.cardWindows(user), want)
	}
}

// 订阅下单只看不含本人订阅的级别：L2 订阅用户选 L1 订阅（组内降级交给商店）允许；L1 订阅用户有排队的 L3 卡，组内升到 L2 允许。
func TestMembership_SubscriptionOrdersIgnoreOwnSubscription(t *testing.T) {
	e := newMemberEnv(t)
	ios := domain.ClientContext{Platform: "ios", Channels: []string{"apple"}}
	listing := func(level int) *domain.Listing {
		for _, l := range e.listingsOn("apple") {
			p, _ := e.svc.GetProduct(t.Context(), l.ProductID)
			if p.Level == level {
				return l
			}
		}
		t.Fatalf("没有 L%d 订阅", level)
		return nil
	}
	user := newUser()
	e.sync(user, e.subTx("orig-1", "t1", 2, domain.OwnershipPurchased, e.clock, e.clock.AddDate(0, 1, 0)), domain.SubscriptionActive, true)
	if _, err := e.svc.CreateOrder(t.Context(), user, domain.CreateOrderInput{ListingID: listing(1).ID, IdempotencyKey: newUser(), Client: ios}); err != nil {
		t.Fatalf("L2 订阅用户选 L1 订阅：%v", err)
	}
	other := newUser()
	e.sync(other, e.subTx("orig-2", "t2", 1, domain.OwnershipPurchased, e.clock, e.clock.AddDate(0, 1, 0)), domain.SubscriptionActive, true)
	e.award(other, 3, "P7D")
	if _, err := e.svc.CreateOrder(t.Context(), other, domain.CreateOrderInput{ListingID: listing(2).ID, IdempotencyKey: newUser(), Client: ios}); err != nil {
		t.Fatalf("L1 订阅用户有排队的 L3 卡，升到 L2：%v", err)
	}
	// 家庭共享的 L2 订阅算在现在的级别里：再买自己的 L1 订阅拒绝。
	third := newUser()
	e.sync(third, e.subTx("orig-3", "t3", 2, domain.OwnershipFamilyShared, e.clock, e.clock.AddDate(0, 1, 0)), domain.SubscriptionActive, true)
	_, err := e.svc.CreateOrder(t.Context(), third, domain.CreateOrderInput{ListingID: listing(1).ID, IdempotencyKey: newUser(), Client: ios})
	wantIs(t, err, domain.ErrPlanChangeUnsupported)
}

func (e *memberEnv) listingsOn(channel string) []*domain.Listing {
	ls, err := e.svc.ListingsByProduct(e.t.Context(), e.subProduct.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, level := range []int{1, 3} {
		ls = append(ls, e.listingsOf(e.subs[level])...)
	}
	var out []*domain.Listing
	for _, l := range ls {
		if l.Channel == channel {
			out = append(out, l)
		}
	}
	return out
}

func (e *memberEnv) listingsOf(ref string) []*domain.Listing {
	all, err := e.env.store.ActiveListings(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	var out []*domain.Listing
	for _, l := range all {
		if l.ExternalRef["productId"] == ref {
			out = append(out, l)
		}
	}
	return out
}

// 家庭共享的订阅 on_hold 时买卡被拒：错误码 subscription_family_shared，扣款失败的文案。
func TestMembership_FamilyOnHoldBlocksCardsWithOwnMessage(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	end := e.clock.AddDate(0, 1, 0)
	tx := e.subTx("family", "t-family", 2, domain.OwnershipFamilyShared, e.clock, end)
	e.sync(user, tx, domain.SubscriptionActive, true)
	_, err := e.buyCard(user, 3, 1)
	wantIs(t, err, domain.ErrSubscriptionFamilyShared)
	e.at(end.Add(time.Hour))
	e.sync(user, tx, domain.SubscriptionOnHold, true)
	_, err = e.buyCard(user, 3, 1)
	wantIs(t, err, domain.ErrSubscriptionFamilySharedOnHold)
	wantCode(t, err, "subscription_family_shared")
	if domain.ErrSubscriptionFamilySharedOnHold.Message == domain.ErrSubscriptionFamilyShared.Message {
		t.Fatal("扣款失败用单独的文案")
	}
}

// 生效中的卡在不同时刻重排多次：不写库、不产生变动记录。被截断时剩余部分在同一次重排里成为排队的时段，剩余量由时段推导。
func TestMembership_ActiveCardRearrangeWritesNothing(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	e.mustBuyCard(user, 2, 1)
	e.mustBuyCard(user, 2, 1)
	segWrites, records := e.env.store.SegmentWrites, len(e.env.store.Changes())
	for range 5 {
		e.advance(3 * day)
		if err := e.svc.Rearrange(t.Context(), user); err != nil {
			t.Fatal(err)
		}
	}
	if e.env.store.SegmentWrites != segWrites || len(e.env.store.Changes()) != records {
		t.Fatal("生效中的卡重排不写库")
	}
	o := e.mustBuyCard(user, 3, 1)
	// 第一张 L2 卡（1/15–2/15）在现在截断，剩余部分在同一次重排里排到 L3 之后，长度就是时段结束 − 截断时刻；第二张没开始过。
	m, err := e.svc.Membership(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	var cut, fresh int
	for _, q := range m.Queued {
		switch {
		case q.Remaining == nil:
			fresh++
		case *q.Remaining == date(2, 15).Sub(e.clock) && q.EndsAt.Sub(q.StartsAt) == *q.Remaining:
			cut++
		default:
			t.Fatalf("排队的剩余由时段推导：%+v %s", q, *q.Remaining)
		}
	}
	if cut != 1 || fresh != 1 {
		t.Fatalf("截断的一份剩余排到后面，没开始过的一份按日历：%+v", m.Queued)
	}
	e.advance(time.Hour)
	if d, err := e.svc.OrderDetail(t.Context(), o.ID); err != nil || d.TermRemaining == nil || len(d.Segments) != 1 || *d.TermRemaining != d.Segments[0].EndsAt.Sub(e.clock) {
		t.Fatalf("生效中的 L3 剩余是时段结束 − now：%+v %v", d, err)
	}
}

// 订阅访问结束、定时任务还没跑：Level 已经返回排队卡的级别（读路径在内存里跑同一个放置）。
func TestMembership_LevelBeforeSweep(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	end := e.clock.AddDate(0, 1, 0)
	e.sync(user, e.subTx("orig-1", "t1", 1, domain.OwnershipPurchased, e.clock, end), domain.SubscriptionActive, true)
	e.award(user, 3, "P7D")
	e.at(end.Add(time.Minute))
	if lvl := e.level(user); lvl != 3 {
		t.Fatalf("sweep 前读到排队卡的级别：%d", lvl)
	}
	m, err := e.svc.Membership(t.Context(), user)
	if err != nil || m.Level != 3 {
		t.Fatalf("前台读到的一致：%+v %v", m, err)
	}
}

// 注销前确认：有还没用完的付费会员卡时长（生效中或排队）时为 true；只有授予、试用的不算。
func TestMembership_RemainingPaidTimeForDeletion(t *testing.T) {
	e := newMemberEnv(t)
	ctx := t.Context()
	gifted := newUser()
	e.award(gifted, 2, "P7D")
	if got, err := e.svc.MembershipRemaining(ctx, gifted); err != nil || got {
		t.Fatalf("授予不算：%v %v", got, err)
	}
	payer := newUser()
	end := e.clock.AddDate(0, 1, 0)
	e.sync(payer, e.subTx("orig-1", "t1", 2, domain.OwnershipPurchased, e.clock, end), domain.SubscriptionActive, true)
	e.award(payer, 3, "P1D")
	if got, _ := e.svc.MembershipRemaining(ctx, payer); got {
		t.Fatal("没有付费会员卡")
	}
	buyer := newUser()
	o := e.mustBuyCard(buyer, 2, 1)
	e.award(buyer, 3, "P1D")
	if got, _ := e.svc.MembershipRemaining(ctx, buyer); !got {
		t.Fatal("排在授予后面的付费卡算")
	}
	e.refund(o, o.AmountCents, 0)
	if got, _ := e.svc.MembershipRemaining(ctx, buyer); got {
		t.Fatal("全额退款收回后不算")
	}
}

// 剩余量只由时段推导（时长不存剩余）：截断后的剩余部分在同一次重排里就成了一段还没开始的时段；重新开始后是时段结束 − now；
// 用完是 0。截断前、重新开始、用完各个时刻读到的都一致，重排不改任何结果。
func TestMembership_RemainingDerivedFromSegments(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	o := e.mustBuyCard(user, 2, 1) // 1/15–2/15
	e.advance(day)
	e.award(user, 3, "P1D") // L2 在 1/16 截断，剩 30 天排到 L3 之后
	remaining := func() *time.Duration {
		d, err := e.svc.OrderDetail(t.Context(), o.ID)
		if err != nil {
			t.Fatal(err)
		}
		return d.TermRemaining
	}
	if r := remaining(); r == nil || *r != 30*day {
		t.Fatalf("排队时是原始 − 已用：%v", r)
	}
	wantWindows(t, e.cardWindows(user), window{3, date(1, 16), date(1, 17)}, window{2, date(1, 17), date(2, 16)})

	// L2 在 1/17 重新开始；重排前后读到的一样。
	e.advance(2 * day)
	if r := remaining(); r == nil || *r != date(2, 16).Sub(e.clock) {
		t.Fatalf("生效中是时段结束 − now：%v", r)
	}
	if err := e.svc.Rearrange(t.Context(), user); err != nil {
		t.Fatal(err)
	}
	wantWindows(t, e.cardWindows(user), window{2, date(1, 17), date(2, 16)})

	e.at(date(2, 20))
	if err := e.svc.Rearrange(t.Context(), user); err != nil {
		t.Fatal(err)
	}
	if lvl := e.level(user); lvl != 0 {
		t.Fatalf("用完后没有会员：%d", lvl)
	}
	if r := remaining(); r == nil || *r != 0 {
		t.Fatalf("用完是 0：%v", r)
	}
}

// 重新放置的剩余部分开始后、一次重排都没有就用完了：原始 − 已用为 0，不再放一遍。
func TestMembership_ReplacedRemainingUsedUpWithoutRearrange(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	e.mustBuyCard(user, 2, 1)
	e.advance(day)
	e.award(user, 3, "P1D")
	e.at(date(2, 20))
	if lvl := e.level(user); lvl != 0 {
		t.Fatalf("读路径：用完了：%d", lvl)
	}
	if err := e.svc.Rearrange(t.Context(), user); err != nil {
		t.Fatal(err)
	}
	if ws := e.cardWindows(user); len(ws) != 0 {
		t.Fatalf("用完的剩余不再放置：%v", ws)
	}
}

// 原始长度按第一段的起点按日历算：1 月 31 日开始的一个月卡被打断两次，剩余总是“到 2 月 28 日的长度 − 已用”，
// 不因为重新放置的起点落在别的月份而变。
func TestMembership_OriginalLengthFromFirstStart(t *testing.T) {
	e := newMemberEnv(t)
	user := newUser()
	e.at(time.Date(2026, 1, 31, 10, 0, 0, 0, shanghai))
	o := e.mustBuyCard(user, 2, 1) // 1/31–2/28，原始 28 天
	e.advance(day)
	e.award(user, 3, "P2D")
	e.advance(3 * day) // L2 在 2/3 重新开始
	e.award(user, 3, "P1D")
	d, err := e.svc.OrderDetail(t.Context(), o.ID)
	if err != nil || d.TermRemaining == nil || *d.TermRemaining != 28*day-2*day {
		t.Fatalf("原始 28 天 − 已用 2 天：%+v %v", d, err)
	}
	var total time.Duration
	for _, s := range e.env.store.UserSegments(user) {
		if s.SourceID == o.ID {
			total += s.EndsAt.Sub(s.StartsAt)
		}
	}
	if total != 28*day {
		t.Fatalf("各段时段长之和 = 原始：%s", total)
	}
}

// 一页 History 多笔交易：结果与逐笔分开同步一致。访问结束后续费同步晚到，排队的卡先接上一段；之后一页里同时带续费和组内
// 升级，与先同步续费、再同步升级相比，卡时段、订阅时段和快照都相同。
func TestMembership_HistoryPageMatchesOneByOne(t *testing.T) {
	type result struct {
		cards, subs []window
		level       int
		until       *time.Time
	}
	run := func(batch bool) result {
		e := newMemberEnv(t)
		user := newUser()
		end := e.clock.AddDate(0, 1, 0)
		e.sync(user, e.subTx("orig-1", "t1", 2, domain.OwnershipPurchased, e.clock, end), domain.SubscriptionActive, true)
		e.award(user, 2, "P10D")
		e.award(user, 1, "P3D")
		e.at(end.Add(5 * time.Minute))
		if _, err := e.svc.RefreshDueMemberships(t.Context()); err != nil {
			t.Fatal(err)
		}
		renewed := e.subTx("orig-1", "t2", 2, domain.OwnershipPurchased, end, end.AddDate(0, 1, 0))
		upgraded := e.subTx("orig-1", "t3", 3, domain.OwnershipPurchased, end.Add(2*time.Minute), end.Add(2*time.Minute).AddDate(0, 1, 0))
		applyPage := func(current domain.StoreTransaction, txs ...domain.StoreTransaction) {
			snap := e.snapshot(current, domain.SubscriptionActive)
			snap.ObservedAt, snap.Renewal.SignedDate = e.clock, e.clock
			e.apply(user, snap, &domain.StoreHistoryPage{Transactions: txs}, nil)
		}
		if batch {
			applyPage(upgraded, renewed, upgraded)
		} else {
			applyPage(renewed, renewed)
			e.advance(time.Second) // 商店的两次状态签名时刻不同
			applyPage(upgraded, upgraded)
		}
		if n := len(e.env.store.Issues()); n != 0 {
			t.Fatalf("同步不产生待处理：%d", n)
		}
		var subs []window
		for _, s := range e.subscriptionSegments(user) {
			subs = append(subs, window{s.Level, s.StartsAt, s.EndsAt})
		}
		var cards []window
		for _, s := range e.env.store.UserSegments(user) {
			if s.TermID != "" {
				cards = append(cards, window{s.Level, s.StartsAt, s.EndsAt})
			}
		}
		st := e.env.store.StoredState(user)
		return result{cards: cards, subs: subs, level: st.Level, until: st.ValidUntil}
	}
	one, page := run(false), run(true)
	wantWindows(t, page.cards, one.cards...)
	wantWindows(t, page.subs, one.subs...)
	if page.level != one.level || page.level != 3 || !equalTimes(page.until, one.until) {
		t.Fatalf("快照：一页 %d %v，逐笔 %d %v", page.level, page.until, one.level, one.until)
	}
	if len(one.cards) != 3 {
		t.Fatalf("卡先接上 5 分钟，之后两份排在订阅后面：%v", one.cards)
	}
}

func equalTimes(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}
