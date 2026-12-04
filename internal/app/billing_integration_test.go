//go:build integration

package app

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
	"uuid"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
	"app.local/internal/modules/billing/events"
	"app.local/internal/platform/dbtx"
	"app.local/internal/platform/payment/wechatpay/wechatpaytest"
	"app.local/internal/platform/postgres/pgtest"
	"app.local/internal/platform/queue"
)

// usageRecorder 是业务模块（如 chat）在 internal/app 里的计量上报适配器的样子：业务模块只依赖自己 domain 的端口，
// 适配器把用量翻译成 billing 的入站事件，在业务事务里入队。
type usageRecorder struct{ q *queue.Inserter }

func (r usageRecorder) Record(ctx context.Context, usageID, userID string, tokens int64, at time.Time) error {
	return r.q.InsertTx(ctx, events.UsageRecorded{UsageID: usageID, UserID: userID, Meter: "chat_tokens", Quantity: tokens, OccurredAt: at})
}

// rewardGranter 是业务模块请求发放的样子：业务 domain 定义端口，组合根适配器在业务事务里入队 events.GrantRequested。
type rewardGranter struct{ q *queue.Inserter }

func (g rewardGranter) Grant(ctx context.Context, grantID, userID, productCode string) error {
	return g.q.InsertTx(ctx, events.GrantRequested{GrantID: grantID, UserID: userID, ProductCode: productCode, Reason: "邀请 3 位好友"})
}

// tierListener 是消费权益变化的业务模块的样子：按 (用户, 种类, 名字) 记下处理过的最大版本，旧版本直接丢弃（事件至少
// 投递一次、可能乱序）。
type tierListener struct {
	mu      sync.Mutex
	version map[string]int64
	level   map[string]int
	applied map[string]int
}

func (l *tierListener) HandleEntitlementChanged(_ context.Context, e events.EntitlementChanged) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := e.UserID + "|" + e.Type + "|" + e.Name
	if e.Version <= l.version[k] {
		return nil
	}
	l.version[k], l.level[k] = e.Version, e.Level
	l.applied[k]++
	return nil
}

func (l *tierListener) snapshot(k string) (int64, int, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.version[k], l.level[k], l.applied[k]
}

// 两条跨模块链路在真实的 Postgres 和 river 上接通：业务事务里入队的用量由 billing 的 worker 计价扣减；
// 用户买了两张不同档位的月卡（假的微信支付下单、发通知），billing 的 worker 入账后发布权益变化，交给组合根登记的监听方。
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
	domaintest.Define(mods.Billing.Service)
	listener := &tierListener{version: map[string]int64{}, level: map[string]int{}, applied: map[string]int{}}
	mods.Billing.AddEntitlementListener(listener)

	svc := mods.Billing.Service
	reward := &domain.Product{Code: "invite_reward", Kind: domain.ProductNonConsumable, Title: "邀请奖励", Status: domain.ProductActive,
		Grants: []domain.Grant{{Type: domain.GrantFeature, Key: "export_pdf"}}}
	if err := svc.CreateProduct(ctx, reward); err != nil {
		t.Fatal(err)
	}
	if err := svc.CreateRate(ctx, &domain.Rate{MeterCode: "chat_tokens", Credits: 3, PerUnits: 1000, EffectiveFrom: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}

	user := uuid.NewV7().String()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, display_name, last_login_at, signup_client) VALUES ($1, '链路验收', now(), 'web')`, user); err != nil {
		t.Fatal(err)
	}
	// 买基础版（1 级）和专业版（2 级）两张月卡（会员级别用业务能力清单预置的）：入账在 worker 里按通知处理，有效级别变化时发布权益变化事件。
	for i, level := range []int{1, 2} {
		p := &domain.Product{Code: fmt.Sprintf("plan_card_%d", level), Kind: domain.ProductNonRenewing, Title: "月卡", Period: "P1M",
			Status: domain.ProductActive, Grants: []domain.Grant{{Type: domain.GrantTier, Group: "plan", Level: level}}}
		if err := svc.CreateProduct(ctx, p); err != nil {
			t.Fatal(err)
		}
		l := &domain.Listing{ProductID: p.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
			Prices: []domain.Price{{Currency: "CNY", AmountCents: int64(1000 * level)}}}
		if err := svc.CreateListing(ctx, l); err != nil {
			t.Fatal(err)
		}
		o, err := svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: uuid.NewV7().String(),
			Client: domain.ClientContext{Platform: "web"}})
		if err != nil || o.ClientPayload["code_url"] == nil {
			t.Fatalf("下单：%+v %v", o, err)
		}
		h, body := wechatpaytest.Notification(fmt.Sprintf("n%d", i), wechatpaytest.Paid("wxweb", o.Number(), fmt.Sprintf("42%d", i), o.AmountCents, time.Now()))
		ack, err := svc.ReceiveNotification(ctx, "wechatpay", domain.RawNotification{Header: h, Body: body})
		if err != nil || ack.Status != 204 {
			t.Fatalf("通知：%+v %v", ack, err)
		}
	}
	usageID := uuid.NewV7().String()
	rec := usageRecorder{in.Queue}
	// 同一笔用量投递两次（业务重试），只扣一次。
	for range 2 {
		if err := in.DBTx.Run(ctx, func(ctx context.Context) error { return rec.Record(ctx, usageID, user, 1500, time.Now()) }); err != nil {
			t.Fatal(err)
		}
	}
	// 业务自己的奖励玩法（邀请满 3 人送导出 PDF）：在业务事务里请求发放，同一个 grant_id 投递两次只发一次。
	grantID := uuid.NewV7().String()
	granter := rewardGranter{in.Queue}
	for range 2 {
		if err := in.DBTx.Run(ctx, func(ctx context.Context) error { return granter.Grant(ctx, grantID, user, "invite_reward") }); err != nil {
			t.Fatal(err)
		}
	}
	workClient, err := queue.NewClient(pool, newWorkers(mods), nil, in.Logger, in.Tracer)
	if err != nil {
		t.Fatal(err)
	}
	if err := workClient.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = workClient.Stop(context.WithoutCancel(ctx)) }()

	deadline := time.Now().Add(15 * time.Second)
	for {
		usages, _, err := svc.Usages(ctx, user, "", 10)
		if err != nil {
			t.Fatal(err)
		}
		var pending int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE finalized_at IS NULL`).Scan(&pending); err != nil {
			t.Fatal(err)
		}
		if len(usages) == 1 && pending == 0 {
			if usages[0].Amount != 5 || usages[0].Overdraft != 5 {
				t.Fatalf("⌈1500 × 3 / 1000⌉ = 5，没有余额全部记为欠额：%+v", usages[0])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("链路没有在 15 秒内处理完：usages=%d pending=%d", len(usages), pending)
		}
		time.Sleep(100 * time.Millisecond)
	}
	version, level, applied := listener.snapshot(user + "|tier|plan")
	// 两条通知由 worker 并发处理，入账顺序不定：先入账专业版时，基础版不改变有效级别（取最高），不发事件；两个事件都发了时，
	// 投递顺序也不定，后到的旧版本被监听方丢掉。所以只断言最终级别，以及监听方处理过的事件数在 1 到最终版本之间。
	if level != 2 || version < 1 || version > 2 || applied < 1 || int64(applied) > version {
		t.Fatalf("监听方最终是级别 2：version=%d level=%d applied=%d", version, level, applied)
	}
	if avail, err := svc.Available(ctx, user, "credits"); err != nil || avail != 0 {
		t.Fatalf("有欠额时可用额度为 0：%d %v", avail, err)
	}
	first, _ := page.New(1, 20)
	awards, err := svc.Awards(ctx, user, first)
	if err != nil || len(awards.Items) != 1 || awards.Items[0].Source != domain.AwardBusiness || awards.Items[0].Reason != "邀请 3 位好友" {
		t.Fatalf("业务发放只发一次，来源是业务发放：%+v %v", awards.Items, err)
	}
	es, err := svc.Entitlements(ctx, user)
	if err != nil || !slices.ContainsFunc(es, func(e domain.Entitlement) bool { return e.Type == domain.EntitlementFeature && e.Name == "export_pdf" }) {
		t.Fatalf("发放后有导出 PDF：%+v %v", es, err)
	}
}
