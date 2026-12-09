package domain_test

import (
	"errors"
	"slices"
	"testing"
	"time"
	"uuid"

	"app.local/internal/kit/errs"
	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
)

var shanghai = time.FixedZone("Asia/Shanghai", 8*3600)

// env 是一套用内存 fake 组装的 Service，时钟可以拨动。
type env struct {
	t     *testing.T
	store *domaintest.Store
	pub   *domaintest.Publisher
	pay   *domaintest.Checkout
	users domaintest.Users
	// channels、define 是重建 Service 用的渠道和登记的名字。
	channels domain.Channels
	define   func(*domain.Service)
	// wrap 不为空时在重建 Service 前改写依赖（如换一个会失败的 Repository），模拟本地故障。
	wrap  func(domain.Deps) domain.Deps
	svc   *domain.Service
	clock time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{
		t:      t,
		store:  domaintest.NewStore(),
		pub:    &domaintest.Publisher{},
		pay:    &domaintest.Checkout{ChannelName: "wechatpay"},
		users:  domaintest.Users{Live: map[string]bool{}},
		clock:  time.Date(2026, 1, 15, 10, 0, 0, 0, shanghai),
		define: domaintest.Define,
	}
	e.store.Now = e.now
	e.withChannels(domain.NewChannels([]domain.Channel{e.pay, &domaintest.Checkout{ChannelName: "alipay"}}, []string{"wechatpay"}))
	return e
}

// withChannels 换一套渠道重建 Service，数据（store）不变。
func (e *env) withChannels(channels domain.Channels) {
	e.channels = channels
	e.rebuild()
}

// withDefinitions 换一套登记的名字重建 Service（模拟开发后来停用了某个名字），数据不变。
func (e *env) withDefinitions(define func(*domain.Service)) {
	e.define = define
	e.rebuild()
}

func (e *env) rebuild() {
	d := e.store.Deps()
	d.Users, d.Publisher, d.Channels = e.users, e.pub, e.channels
	d.Config = domain.Config{Location: shanghai, OrderTTL: 30 * time.Minute, RedeemPlatforms: []string{"web"}}
	if e.wrap != nil {
		d = e.wrap(d)
	}
	e.svc = domain.NewService(d)
	e.define(e.svc)
}

func (e *env) now() time.Time { return e.clock }

func (e *env) advance(d time.Duration) { e.clock = e.clock.Add(d) }

func (e *env) at(t time.Time) { e.clock = t }

func newUser() string { return uuid.NewV7().String() }

// product 建一个已发布的商品。
func (e *env) product(p domain.Product) *domain.Product {
	e.t.Helper()
	p.Status = domain.ProductActive
	if err := e.svc.CreateProduct(e.t.Context(), &p); err != nil {
		e.t.Fatalf("CreateProduct(%s): %v", p.Code, err)
	}
	return &p
}

// listing 把商品以 amount 分上架到微信支付。
func (e *env) listing(p *domain.Product, amount int64) *domain.Listing {
	e.t.Helper()
	l := &domain.Listing{
		ProductID: p.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		Prices: []domain.Price{{Currency: "CNY", AmountCents: amount}},
	}
	if err := e.svc.CreateListing(e.t.Context(), l); err != nil {
		e.t.Fatalf("CreateListing(%s): %v", p.Code, err)
	}
	return l
}

var webClient = domain.ClientContext{Platform: "web", Version: "abc1234"}

// buy 下单并确认支付，返回已付的订单。
func (e *env) buy(userID string, l *domain.Listing, qty int64) *domain.Order {
	e.t.Helper()
	o, err := e.svc.CreateOrder(e.t.Context(), userID, domain.CreateOrderInput{
		ListingID: l.ID, Quantity: qty, IdempotencyKey: uuid.NewV7().String(), Client: webClient,
	})
	if err != nil {
		e.t.Fatalf("CreateOrder: %v", err)
	}
	if err := e.svc.ConfirmPayment(e.t.Context(), "wechatpay", o.ID, domain.PaymentResult{
		ChannelTxnID: "txn-" + o.ID, AmountCents: o.AmountCents, Currency: o.Currency, PaidAt: e.clock,
	}); err != nil {
		e.t.Fatalf("ConfirmPayment: %v", err)
	}
	return o
}

func (e *env) tier(userID, group string) int {
	e.t.Helper()
	level, err := e.svc.TierLevel(e.t.Context(), userID, group)
	if err != nil {
		e.t.Fatal(err)
	}
	return level
}

func (e *env) balance(userID, key string) domain.QuotaBalance {
	e.t.Helper()
	bs, err := e.svc.Balances(e.t.Context(), userID)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, b := range bs {
		if b.Key == key {
			return b
		}
	}
	return domain.QuotaBalance{Key: key, ByKind: map[domain.BucketKind]int64{}}
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	e, ok := errs.As(err)
	if !ok || e.Code != code {
		t.Fatalf("error = %v, want code %s", err, code)
	}
}

func wantIs(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("error = %v, want %v", err, target)
	}
}

// 常用的商品形状：AI 应用的档位月卡、年卡、加油包、充值、买断。
func proMonthCard() domain.Product {
	return domain.Product{
		Code: "plan_pro_card", Kind: domain.ProductNonRenewing, Title: "Pro 月卡", Period: "P1M",
		Grants: []domain.Grant{
			{Type: domain.GrantTier, Group: "plan", Level: 2},
			{Type: domain.GrantFeature, Key: "export_pdf"},
			{Type: domain.GrantQuota, Key: "credits", Amount: 5000, Per: "P1M"},
		},
	}
}

func maxMonthCard() domain.Product {
	return domain.Product{
		Code: "plan_max_card", Kind: domain.ProductNonRenewing, Title: "Max 月卡", Period: "P1M",
		Grants: []domain.Grant{
			{Type: domain.GrantTier, Group: "plan", Level: 3},
			{Type: domain.GrantQuota, Key: "credits", Amount: 20000, Per: "P1M"},
		},
	}
}

func basicYearCard() domain.Product {
	return domain.Product{
		Code: "plan_basic_year", Kind: domain.ProductNonRenewing, Title: "Basic 年卡", Period: "P1Y",
		Grants: []domain.Grant{
			{Type: domain.GrantTier, Group: "plan", Level: 1},
			{Type: domain.GrantQuota, Key: "credits", Amount: 1000, Per: "P1M"},
		},
	}
}

func addon2000() domain.Product {
	return domain.Product{
		Code: "addon_credits_2000", Kind: domain.ProductConsumable, Title: "加油包 2000",
		Grants:           []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 2000, ValidFor: "P30D"}},
		PurchaseRequires: domain.Conditions{MinTier: &domain.Requirement{Group: "plan", MinTierLevel: 1}},
	}
}

func topup100() domain.Product {
	return domain.Product{
		Code: "topup_credits", Kind: domain.ProductConsumable, Title: "充值",
		Grants: []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 100, Kind: domain.BucketTopup}},
	}
}

func templatesPack() domain.Product {
	return domain.Product{
		Code: "premium_templates", Kind: domain.ProductNonConsumable, Title: "高级模板包",
		Grants: []domain.Grant{{Type: domain.GrantFeature, Key: "premium_templates"}},
	}
}

var pageSortCreated = page.Sort{Field: "created_at"}

func firstPage(t *testing.T) page.Request {
	t.Helper()
	p, err := page.New(1, 100)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// offerFor 是用户在网页端看到的这个上架项所在的商品列表项。
func (e *env) offerFor(user string, l *domain.Listing) domain.CatalogItem {
	e.t.Helper()
	cat, err := e.svc.Catalog(e.t.Context(), user, webClient)
	if err != nil {
		e.t.Fatal(err)
	}
	items := cat.Addons
	for _, g := range cat.Groups {
		items = append(items, g.Tiers...)
	}
	for _, it := range items {
		if slices.ContainsFunc(it.Listings, func(x *domain.Listing) bool { return x.ID == l.ID }) {
			return it
		}
	}
	e.t.Fatalf("商品列表里没有上架项 %s", l.ID)
	return domain.CatalogItem{}
}

// runSweep 跑一轮扫描，再像 worker 一样逐个执行它入队的对齐任务（billing_order_sync → SyncOrder）。返回对齐成功的订单数，
// 有失败的返回最后一个错误。
func (e *env) runSweep(scan func() (int, error)) (int, error) {
	e.t.Helper()
	before := len(e.pub.OrderSyncs)
	if _, err := scan(); err != nil {
		return 0, err
	}
	n := 0
	var last error
	for _, id := range e.pub.OrderSyncs[before:] {
		if err := e.svc.SyncOrder(e.t.Context(), id); err != nil {
			last = err
			continue
		}
		n++
	}
	return n, last
}

func (e *env) runOrderSweep() (int, error) {
	return e.runSweep(func() (int, error) { return e.svc.CloseExpiredOrders(e.t.Context()) })
}

func (e *env) runDeliverySweep() (int, error) {
	return e.runSweep(func() (int, error) { return e.svc.ConfirmDueDeliveries(e.t.Context()) })
}
