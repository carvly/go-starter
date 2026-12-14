package domain_test

import (
	"errors"
	"fmt"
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
	d.Config = domain.Config{Location: shanghai, OrderTTL: 30 * time.Minute, RedeemPlatforms: []string{"web"}, Currency: "CNY"}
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
		AmountCents: amount,
	}
	if err := e.svc.CreateListing(e.t.Context(), l); err != nil {
		e.t.Fatalf("CreateListing(%s): %v", p.Code, err)
	}
	return l
}

// webClient 是电脑浏览器（支付环境 desktop_web），mobileWebClient 是手机浏览器（mobile_web）。
var (
	webClient       = domain.ClientContext{Platform: "web", OS: "macos", Version: "abc1234"}
	mobileWebClient = domain.ClientContext{Platform: "web", OS: "ios", Version: "abc1234"}
)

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

func firstPage(t *testing.T) page.Request {
	t.Helper()
	p, err := page.New(1, 100)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// offerFor 是用户在网页端看到的这个上架项所在的商品列表项。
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

// level 是用户现在的会员级别（Service.Level）。
func (e *env) level(userID string) int {
	e.t.Helper()
	level, err := e.svc.Level(e.t.Context(), userID)
	if err != nil {
		e.t.Fatal(err)
	}
	return level
}

// 常用的商品形状：三个级别的会员卡。
func proMonthCard() domain.Product {
	return domain.Product{Code: "pro_card", Kind: domain.ProductMembershipCard, Title: "旗舰版会员卡", Level: 2, Duration: "P1M"}
}

func maxMonthCard() domain.Product {
	return domain.Product{Code: "max_card", Kind: domain.ProductMembershipCard, Title: "至尊版会员卡", Level: 3, Duration: "P1M"}
}

func basicYearCard() domain.Product {
	return domain.Product{Code: "basic_year", Kind: domain.ProductMembershipCard, Title: "专业版年卡", Level: 1, Duration: "P1Y"}
}

func basicMonthCard() domain.Product {
	return domain.Product{Code: "basic_card", Kind: domain.ProductMembershipCard, Title: "专业版会员卡", Level: 1, Duration: "P1M"}
}

// timeline 是用户现在和以后的时段（结束晚于现在的），按开始时间排序：卡和订阅都在。
func (e *env) timeline(userID string) []*domain.Segment {
	e.t.Helper()
	var out []*domain.Segment
	for _, s := range e.store.UserSegments(userID) {
		if s.EndsAt.After(e.clock) {
			out = append(out, s)
		}
	}
	return out
}

// cardWindows 是用户现在和以后的卡时段（级别、起止），按开始时间排序。
func (e *env) cardWindows(userID string) []window {
	e.t.Helper()
	var out []window
	for _, s := range e.timeline(userID) {
		if s.TermID != "" {
			out = append(out, window{s.Level, s.StartsAt, s.EndsAt})
		}
	}
	return out
}

type window struct {
	level      int
	start, end time.Time
}

func (w window) String() string {
	return fmt.Sprintf("L%d[%s, %s)", w.level, w.start.Format(time.RFC3339), w.end.Format(time.RFC3339))
}

func wantWindows(t *testing.T, got []window, want ...window) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("时段 = %v, want %v", got, want)
	}
	for i := range got {
		if got[i].level != want[i].level || !got[i].start.Equal(want[i].start) || !got[i].end.Equal(want[i].end) {
			t.Fatalf("时段 = %v, want %v", got, want)
		}
	}
}

// offerFor 是用户在网页端看到的这个上架项所在的商品列表项。
func (e *env) offerFor(user string, l *domain.Listing) domain.CatalogItem {
	e.t.Helper()
	items, err := e.svc.Catalog(e.t.Context(), user, webClient)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, it := range items {
		if slices.ContainsFunc(it.Listings, func(x *domain.Listing) bool { return x.ID == l.ID }) {
			return it
		}
	}
	e.t.Fatalf("商品列表里没有上架项 %s", l.ID)
	return domain.CatalogItem{}
}

// delivered 报告订单的会员时长已经放进时间线、没有收回。
func (e *env) delivered(o *domain.Order) bool {
	for _, t := range e.store.Terms(o.UserID) {
		if t.SourceID == o.ID && t.RevokedAt == nil {
			return true
		}
	}
	return false
}

// cards 是用户没有收回的会员卡件数合计（每笔订单、授予的件数相加）：入账几次、收回没有，按它判断。
func (e *env) cards(userID string) int64 {
	var n int64
	for _, t := range e.store.Terms(userID) {
		if t.RevokedAt == nil {
			n += t.Count
		}
	}
	return n
}

// payCard 是测支付流程用的一张专业版会员卡（每件 1 个月）。
func payCard() domain.Product {
	return domain.Product{Code: "pay_card", Kind: domain.ProductMembershipCard, Title: "专业版会员卡", Level: 1, Duration: "P1M"}
}

// subscribe 直接写一条订阅和它覆盖现在的访问时段（active、grace 时；on_hold 时访问已经结束），再重排：判断函数和放置只看这些
// 事实，不走商店同步（商店同步见 subscription_test.go）。
func (e *env) subscribe(user string, level int, ownership domain.Ownership, status domain.SubscriptionStatus) *domain.Subscription {
	e.t.Helper()
	ctx := e.t.Context()
	sub := &domain.Subscription{ID: newUser(), UserID: user, ProductID: newUser(), Channel: "apple", ChannelApp: "app", ChannelRef: newUser(),
		ChannelGroup: "group", Status: status, AutoRenew: true, Ownership: ownership, CurrentTransactionID: newUser(),
		CurrentPeriodStart: e.clock.Add(-day), CurrentPeriodEnd: e.clock.AddDate(0, 1, 0), ObservedAt: e.clock}
	end := sub.CurrentPeriodEnd
	if status == domain.SubscriptionOnHold {
		sub.CurrentPeriodEnd, end = e.clock.Add(-time.Hour), e.clock.Add(-time.Hour)
	}
	if err := e.store.CreateSubscription(ctx, sub); err != nil {
		e.t.Fatal(err)
	}
	if err := e.store.InsertSegment(ctx, &domain.Segment{ID: newUser(), UserID: user, Level: level, SourceType: domain.SourceSubscription,
		SourceID: sub.ID, ProductID: sub.ProductID, StartsAt: sub.CurrentPeriodStart, EndsAt: end}); err != nil {
		e.t.Fatal(err)
	}
	if err := e.svc.Rearrange(ctx, user); err != nil {
		e.t.Fatal(err)
	}
	return sub
}
