//go:build integration

package app

import (
	"context"
	"sync"
	"testing"
	"time"
	"uuid"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/events"
	"app.local/internal/platform/dbtx"
	"app.local/internal/platform/payment/wechatpay/wechatpaytest"
	"app.local/internal/platform/postgres/pgtest"
	"app.local/internal/platform/queue"
)

// rewardGranter 是业务模块请求发放的样子：业务 domain 定义端口，组合根适配器在业务事务里入队 events.GrantRequested。
type rewardGranter struct{ q *queue.Inserter }

func (g rewardGranter) Grant(ctx context.Context, grantID, userID string) error {
	return g.q.InsertTx(ctx, events.GrantRequested{GrantID: grantID, UserID: userID, Level: 1, Duration: "P7D", Reason: "邀请 3 位好友"})
}

// levelListener 是消费会员级别变化的业务模块的样子：按用户记下处理过的最大版本，旧版本直接丢弃（事件至少投递一次、
// 可能乱序）。
type levelListener struct {
	mu      sync.Mutex
	version map[string]int64
	level   map[string]int
	applied map[string]int
}

func (l *levelListener) HandleMembershipChanged(_ context.Context, e events.MembershipChanged) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := e.UserID
	if e.Version <= l.version[k] {
		return nil
	}
	l.version[k], l.level[k] = e.Version, e.Level
	l.applied[k]++
	return nil
}

func (l *levelListener) snapshot(k string) (int64, int, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.version[k], l.level[k], l.applied[k]
}

// 两条跨模块链路在真实的 Postgres 和 river 上接通：业务事务里入队的发放（GrantRequested）由 billing 的 worker 按级别 + 时长
// 发放；用户买了会员卡（假的微信支付下单、发通知），billing 的 worker 入账后发布级别变化，交给组合根登记的监听方。
// 只用 1 级：项目登记几级由业务能力清单决定，每个项目都有 1 级；多级之间的排位由 billing 的 domain 测试覆盖。
func TestBilling_CrossModuleChains(t *testing.T) {
	ctx := t.Context()
	pay := wechatpaytest.NewServer(t)
	for k, v := range map[string]string{
		"WECHATPAY_MCH_ID": wechatpaytest.MchID, "WECHATPAY_API_V3_KEY": wechatpaytest.APIv3Key,
		"WECHATPAY_PRIVATE_KEY": wechatpaytest.PrivateKey(), "WECHATPAY_CERT_SERIAL": wechatpaytest.CertSerial,
		"WECHATPAY_PUBLIC_KEY_ID": wechatpaytest.PublicKeyID, "WECHATPAY_PUBLIC_KEY": wechatpaytest.PublicKey(),
		"WECHATPAY_APP_IDS": "native:wxweb", "WECHATPAY_NOTIFY_URL": "https://api.example.com/v1/billing/notify/wechatpay",
		"WECHATPAY_BASE_URL": pay.URL,
	} {
		t.Setenv(k, v)
	}
	in := newZeroInfra()
	pool := pgtest.Pool(t, migrationSources()...)
	in.Pool, in.DBTx = pool, dbtx.NewHandle(pool)
	insertClient, err := queue.NewClient(pool, nil, nil, in.Logger, in.Tracer)
	if err != nil {
		t.Fatal(err)
	}
	in.Queue = queue.NewInserter(insertClient, in.DBTx)
	mods := buildModules(in, testModuleConfigs(t))
	listener := &levelListener{version: map[string]int64{}, level: map[string]int{}, applied: map[string]int{}}
	mods.Billing.AddMembershipListener(listener)

	svc := mods.Billing.Service

	user := uuid.NewV7().String()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, display_name, last_login_at, signup_client) VALUES ($1, '链路验收', now(), 'web')`, user); err != nil {
		t.Fatal(err)
	}
	workClient, err := queue.NewClient(pool, newWorkers(mods), nil, in.Logger, in.Tracer)
	if err != nil {
		t.Fatal(err)
	}
	if err := workClient.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = workClient.Stop(context.WithoutCancel(ctx)) }()
	// drain 等队列里的任务都处理完。
	drain := func() {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for {
			var pending int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE finalized_at IS NULL`).Scan(&pending); err != nil {
				t.Fatal(err)
			}
			if pending == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("链路没有在 15 秒内处理完：pending=%d", pending)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	// 买一张 1 级会员卡：入账在 worker 里按通知处理，级别变化时发布事件。
	p := &domain.Product{Code: "card_1", Kind: domain.ProductMembershipCard, Title: "会员卡", Level: 1, Duration: "P1M",
		Status: domain.ProductActive}
	if err := svc.CreateProduct(ctx, p); err != nil {
		t.Fatal(err)
	}
	l := &domain.Listing{ProductID: p.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		AmountCents: 1000}
	if err := svc.CreateListing(ctx, l); err != nil {
		t.Fatal(err)
	}
	o, err := svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: uuid.NewV7().String(),
		Client: domain.ClientContext{Platform: "web", OS: "macos"}})
	if err != nil || o.ClientPayload["code_url"] == nil {
		t.Fatalf("下单：%+v %v", o, err)
	}
	h, body := wechatpaytest.Notification("n0", wechatpaytest.Paid("wxweb", o.Number(), "420", o.AmountCents, time.Now()))
	ack, err := svc.ReceiveNotification(ctx, "wechatpay", domain.RawNotification{Header: h, Body: body})
	if err != nil || ack.Status != 204 {
		t.Fatalf("通知：%+v %v", ack, err)
	}
	drain()
	// 业务自己的奖励玩法（邀请满 3 人送 7 天会员）：在业务事务里请求发放，同一个 grant_id 投递两次只发一次。
	grantID := uuid.NewV7().String()
	granter := rewardGranter{in.Queue}
	for range 2 {
		if err := in.DBTx.Run(ctx, func(ctx context.Context) error { return granter.Grant(ctx, grantID, user) }); err != nil {
			t.Fatal(err)
		}
	}

	drain()
	version, level, applied := listener.snapshot(user)
	// 入账时级别 0 → 1 发布一次；业务发放只延长时长、级别不变，不再发布。
	if level != 1 || version != 1 || applied != 1 {
		t.Fatalf("监听方收到一次级别变化，最终是级别 1：version=%d level=%d applied=%d", version, level, applied)
	}
	if got, err := svc.Level(ctx, user); err != nil || got != 1 {
		t.Fatalf("现在的级别是 1：%d %v", got, err)
	}
	first, _ := page.New(1, 20)
	awards, err := svc.Awards(ctx, user, first)
	if err != nil || len(awards.Items) != 1 || awards.Items[0].Source != domain.AwardBusiness || awards.Items[0].Reason != "邀请 3 位好友" ||
		awards.Items[0].Level != 1 || awards.Items[0].Duration != "P7D" {
		t.Fatalf("业务发放只发一次，来源是业务发放，级别 + 时长：%+v %v", awards.Items, err)
	}
}
