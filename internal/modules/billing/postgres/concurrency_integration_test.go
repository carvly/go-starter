//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
	"uuid"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
	"app.local/internal/modules/billing/postgres"
)

// placed 是用户的一段会员卡时段（级别、起止）。
type placed struct {
	level      int
	start, end time.Time
}

// placedCards 是用户长度大于 0 的会员卡时段，按开始时间排序。
func (e *pgEnv) placedCards(t *testing.T, user string) []placed {
	t.Helper()
	rows, err := e.h.Resolve(t.Context()).Query(t.Context(), `SELECT level, starts_at, ends_at FROM membership_segments
		WHERE user_id = $1 AND term_id IS NOT NULL AND ends_at > starts_at ORDER BY starts_at`, user)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []placed
	for rows.Next() {
		var p placed
		if err := rows.Scan(&p.level, &p.start, &p.end); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

// concurrencyEnv 是卖会员卡（微信支付）和订阅（Apple）的 Service，时钟固定在 clock：并发和串行的每一步都用同一个 now，
// 结果只由最终的事实决定，可以逐项比较。
type concurrencyEnv struct {
	*pgEnv
	clock time.Time
}

func newConcurrencyEnv(t *testing.T) *concurrencyEnv {
	t.Helper()
	e := &concurrencyEnv{clock: time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)}
	e.pgEnv = newPGService(t, func(d *domain.Deps) {
		d.Users = domaintest.Users{DefaultLive: true}
		d.Channels = domain.NewChannels([]domain.Channel{&domaintest.Checkout{ChannelName: "wechatpay"}, &pgStore{}}, []string{"wechatpay", "apple"})
		d.Config.OrderTTL = 24 * time.Hour
		d.Now = func() time.Time { return e.clock }
	})
	return e
}

// concurrencyFacts 是一个用户会员的全部可比较事实（不含 ID 和写入时刻）。
type concurrencyFacts struct {
	Cards, Subs []placed
	// Terms 是每份时长“级别/来源/是否收回/各段时段长之和”，排序后比较。
	Terms        []string
	Changes      map[string]int
	Level        int
	ValidUntil   *time.Time
	Fulfillments []string
}

func (e *concurrencyEnv) facts(t *testing.T, user string, orders ...*domain.Order) concurrencyFacts {
	t.Helper()
	ctx := t.Context()
	q := e.h.Resolve(ctx)
	f := concurrencyFacts{Cards: e.placedCards(t, user), Changes: map[string]int{}}
	rows, err := q.Query(ctx, `SELECT level, starts_at, ends_at FROM membership_segments WHERE user_id = $1 AND term_id IS NULL ORDER BY starts_at`, user)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var p placed
		if err := rows.Scan(&p.level, &p.start, &p.end); err != nil {
			t.Fatal(err)
		}
		f.Subs = append(f.Subs, p)
	}
	rows.Close()
	rows, err = q.Query(ctx, `SELECT t.level || '/' || t.source_type || '/' || (t.revoked_at IS NOT NULL)::text || '/' ||
			coalesce((SELECT sum(s.ends_at - s.starts_at)::text FROM membership_segments s WHERE s.term_id = t.id), '-')
		FROM membership_terms t WHERE t.user_id = $1 ORDER BY 1`, user)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		f.Terms = append(f.Terms, v)
	}
	rows.Close()
	rows, err = q.Query(ctx, `SELECT kind, count(*) FROM membership_changes WHERE user_id = $1 GROUP BY kind`, user)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var kind string
		var n int
		if err := rows.Scan(&kind, &n); err != nil {
			t.Fatal(err)
		}
		f.Changes[kind] = n
	}
	rows.Close()
	if err := q.QueryRow(ctx, `SELECT level, valid_until FROM membership_states WHERE user_id = $1`, user).Scan(&f.Level, &f.ValidUntil); err != nil {
		t.Fatal(err)
	}
	for _, o := range orders {
		got, err := e.svc.Order(ctx, o.UserID, o.ID)
		if err != nil {
			t.Fatal(err)
		}
		f.Fulfillments = append(f.Fulfillments, string(got.Status)+"/"+string(got.Fulfillment))
	}
	return f
}

// 同一用户并发入账、兑换、发放、订阅同步和到期快照的重排：都在用户锁里串行（锁顺序 LockUser → LockState，不死锁），结果与
// 按固定顺序串行执行一致。场景：订阅访问在 T0+1h 结束、续费还没同步，排在后面的 L3 授予已经接上，快照的 valid_until 已到
// （sweep 一定会处理这个用户）；此时同时到达：续费同步晚到（L3 让位）、两笔订阅之前下的会员卡入账（有订阅，不发放）、兑换
// （有订阅，拒绝）、员工发放 L1、两次 sweep。
func TestService_ConcurrentSourcesMatchSerial(t *testing.T) {
	run := func(t *testing.T, concurrent bool) concurrencyFacts {
		e := newConcurrencyEnv(t)
		ctx := t.Context()
		t0 := e.clock
		user := uuid.NewV7().String()
		low := proCard()
		low.Code, low.Level = "basic_card", 1
		cardLow, cardHigh := e.sell(t, low, 1000), e.sell(t, proCard(), 5800)
		orders := []*domain.Order{e.order(t, user, cardLow, 1), e.order(t, user, cardHigh, 2)}
		sub := proCard()
		sub.Code, sub.Kind, sub.Duration, sub.Status = "pro_subscription", domain.ProductSubscription, "", domain.ProductActive
		if err := e.svc.CreateProduct(ctx, &sub); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.CreateListing(ctx, &domain.Listing{ProductID: sub.ID, Channel: "apple", ChannelApp: "com.example.app",
			ExternalRef: map[string]string{"productId": "pro.monthly"}, PriceSource: domain.PriceChannel, Status: domain.ListingActive}); err != nil {
			t.Fatal(err)
		}
		_, codes, err := e.svc.CreateRedeemBatch(ctx, domain.RedeemBatchInput{Name: "活动", Purpose: domain.RedeemCampaign, Level: 2, Duration: "P7D", CodeCount: 1})
		if err != nil {
			t.Fatal(err)
		}
		first := storeTransaction("txn-1", "pro.monthly", t0.Add(-time.Hour), t0.Add(time.Hour))
		apply := func(tx domain.StoreTransaction) error {
			snap := storeSnapshot(tx, domain.SubscriptionActive)
			return e.svc.ApplyStoreState(ctx, domain.ApplyStoreStateInput{OwnerID: user, Current: &snap})
		}
		if err := apply(first); err != nil {
			t.Fatal(err)
		}
		e.award(t, user, 3, "P1D")
		e.clock = t0.Add(2 * time.Hour)
		if due, err := e.svc.Level(ctx, user); err != nil || due != 3 {
			t.Fatalf("续费没同步，排队的 L3 已经接上：%d %v", due, err)
		}
		renewal := storeTransaction("txn-2", "pro.monthly", t0.Add(time.Hour), t0.Add(time.Hour).AddDate(0, 1, 0))
		renewal.SignedDate = e.clock
		swept := make([]int, 2)
		ops := []func() error{
			func() error { return apply(renewal) },
			func() error {
				return e.svc.ConfirmPayment(ctx, "wechatpay", orders[0].ID, domain.PaymentResult{ChannelTxnID: "t-0", AmountCents: orders[0].AmountCents, Currency: "CNY", PaidAt: e.clock})
			},
			func() error {
				return e.svc.ConfirmPayment(ctx, "wechatpay", orders[1].ID, domain.PaymentResult{ChannelTxnID: "t-1", AmountCents: orders[1].AmountCents, Currency: "CNY", PaidAt: e.clock})
			},
			func() error {
				if _, err := e.svc.Redeem(ctx, user, codes[0], web); !errors.Is(err, domain.ErrSubscriptionActive) {
					return fmt.Errorf("有订阅时兑换被拒：%v", err)
				}
				return nil
			},
			func() error {
				_, err := e.svc.GrantAward(ctx, domain.AwardInput{UserID: user, Level: 1, Duration: "P3D", Source: domain.AwardAdmin,
					StaffID: uuid.NewV7().String(), Reason: "补偿", IdempotencyKey: "grant-1"})
				return err
			},
			func() (err error) { swept[0], err = e.svc.RefreshDueMemberships(ctx); return err },
			func() (err error) { swept[1], err = e.svc.RefreshDueMemberships(ctx); return err },
		}
		if concurrent {
			// 先在另一个事务里锁住用户：两次 sweep 都在锁放开前读到这个到期的快照，进入 LockUser → 重排 → LockState。
			e.whileUserLocked(t, user, func() []error { return parallel(len(ops), func(i int) error { return ops[i]() }) })
			if swept[0] == 0 || swept[1] == 0 {
				t.Fatalf("sweep 处理到这个用户：%v", swept)
			}
		} else {
			// 串行：sweep 先跑（L3 接上），再续费、入账、兑换、发放，最后再 sweep。
			order := []int{5, 0, 1, 2, 3, 4, 6}
			for _, i := range order {
				if err := ops[i](); err != nil {
					t.Fatal(err)
				}
			}
		}
		return e.facts(t, user, orders...)
	}
	serial := run(t, false)
	concurrent := run(t, true)
	if !reflect.DeepEqual(serial, concurrent) {
		t.Fatalf("并发结果与串行不一致：\n串行 %+v\n并发 %+v", serial, concurrent)
	}
	// 串行结果本身符合规则：L3 在续费到达时让位，剩余 23 小时排到订阅之后，L1 接在后面；两笔入账不发放。
	subEnd := serial.Subs[len(serial.Subs)-1].end
	if len(serial.Cards) != 3 || serial.Cards[1].level != 3 || !serial.Cards[1].start.Equal(subEnd) || serial.Cards[1].end.Sub(subEnd) != 23*time.Hour ||
		serial.Cards[2].level != 1 || !serial.Cards[2].start.Equal(serial.Cards[1].end) || serial.Level != 2 || serial.Changes["cut"] != 1 {
		t.Fatalf("串行结果：%+v", serial)
	}
	for _, f := range serial.Fulfillments {
		if f != "paid/undeliverable" {
			t.Fatalf("有订阅时入账不发放：%v", serial.Fulfillments)
		}
	}
}

// whileUserLocked 先在另一个事务里锁住用户，再执行 fn（并发的各个操作），等它们都卡在锁上之后放开。
func (e *pgEnv) whileUserLocked(t *testing.T, user string, fn func() []error) {
	t.Helper()
	locked, release := make(chan struct{}), make(chan struct{})
	held := make(chan error, 1)
	go func() {
		held <- e.h.Run(t.Context(), func(ctx context.Context) error {
			if err := postgres.NewMembershipRepository(e.h).LockUser(ctx, user); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	done := make(chan []error, 1)
	go func() { done <- fn() }()
	time.Sleep(500 * time.Millisecond)
	close(release)
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	noErrors(t, <-done)
}
