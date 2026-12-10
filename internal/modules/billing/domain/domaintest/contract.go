package domaintest

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"app.local/internal/kit/page"
	"app.local/internal/kit/uow"
	"app.local/internal/modules/billing/domain"
)

// Stores 是共用同一个存储的全部 Repository，契约用例对内存 fake 和 Postgres 实现各跑一遍。
type Stores struct {
	Catalog       domain.CatalogRepository
	Meters        domain.MeterRepository
	Orders        domain.OrderRepository
	Refunds       domain.RefundRepository
	Issues        domain.IssueRepository
	Awards        domain.AwardRepository
	Trials        domain.TrialRepository
	Redeem        domain.RedeemRepository
	Promotions    domain.PromotionRepository
	Notifications domain.ChannelNotificationRepository
	Subscriptions domain.SubscriptionRepository
	Reclaims      domain.ReclaimRepository
	Entitlements  domain.EntitlementRepository
	Quota         domain.QuotaRepository
	UserData      domain.UserDataStore
	// UoW 包住需要事务的调用（行锁、advisory lock）。
	UoW uow.UnitOfWork
}

// StoresFrom 从 domain.Deps 取出全部 Repository 和工作单元：内存实现（Store.Deps）和 Postgres 实现（postgres.Deps）都由它
// 转成 Stores，新增 Repository 时只改 Deps 的构造和这里。
func StoresFrom(d domain.Deps) Stores {
	return Stores{
		Catalog: d.Catalog, Meters: d.Meters, Orders: d.Orders, Refunds: d.Refunds, Issues: d.Issues, Awards: d.Awards, Trials: d.Trials, Redeem: d.Redeem, Promotions: d.Promotions,
		Notifications: d.Notifications, Subscriptions: d.Subscriptions, Reclaims: d.Reclaims,
		Entitlements: d.Entitlements, Quota: d.Quota, UserData: d.UserData, UoW: d.UoW,
	}
}

// FakeStores 是一套共用一个 Store 的内存实现。
func FakeStores() Stores { return StoresFrom(NewStore().Deps()) }

// immediate 不开真事务，但和 dbtx 一样把事务标记进 ctx（uow.InTransaction 为真），成功后执行 AfterCommit：事务里不该做的
// 调用（如资格规则）在内存测试里也能发现。
type immediate struct{}

func (immediate) Run(ctx context.Context, fn func(context.Context) error) error {
	txCtx, hooks := uow.WithHooks(ctx)
	if err := fn(txCtx); err != nil {
		return err
	}
	hooks.Committed(ctx)
	return nil
}

var base = time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)

func id() string { return uuid.NewV7().String() }

func ptr[T any](v T) *T { return &v }

// utc 把结构体里的时间统一成 UTC，DeepEqual 才能比较从库里读回来的值（pgx 按本地时区返回）。
func utc(v any) {
	rv := reflect.ValueOf(v).Elem()
	for i := range rv.NumField() {
		f := rv.Field(i)
		switch t := f.Interface().(type) {
		case time.Time:
			f.Set(reflect.ValueOf(t.UTC()))
		case *time.Time:
			if t != nil {
				f.Set(reflect.ValueOf(ptr(t.UTC())))
			}
		}
	}
}

func same[T any](t *testing.T, what string, want, got *T) {
	t.Helper()
	w, g := *want, *got
	utc(&w)
	utc(&g)
	if !reflect.DeepEqual(w, g) {
		t.Fatalf("%s 读回的值不同：\nwant %+v\n got %+v", what, w, g)
	}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("error = %v, want %v", err, target)
	}
}

// RunContract 是全部 billing Repository 的行为契约。newStores 每次返回空的存储。
func RunContract(t *testing.T, newStores func(t *testing.T) Stores) {
	t.Run("商品", func(t *testing.T) { productContract(t, newStores(t)) })
	t.Run("商品搜索", func(t *testing.T) { productSearchContract(t, newStores(t)) })
	t.Run("上架项", func(t *testing.T) { listingContract(t, newStores(t)) })
	t.Run("计量项与费率", func(t *testing.T) { meterContract(t, newStores(t)) })
	t.Run("订单", func(t *testing.T) { orderContract(t, newStores(t)) })
	t.Run("关单", func(t *testing.T) { closeContract(t, newStores(t)) })
	t.Run("边界语义", func(t *testing.T) { edgeContract(t, newStores(t)) })
	t.Run("确认发货", func(t *testing.T) { deliveryContract(t, newStores(t)) })
	t.Run("渠道通知收件箱", func(t *testing.T) { channelNotificationContract(t, newStores(t)) })
	t.Run("商店订阅与交易存储", func(t *testing.T) { subscriptionContract(t, newStores(t)); storeRepositoryContract(t, newStores(t)) })
	t.Run("权益时段与快照", func(t *testing.T) { entitlementContract(t, newStores(t)) })
	t.Run("发放计划", func(t *testing.T) { allowanceContract(t, newStores(t)) })
	t.Run("额度桶、用量与欠额", func(t *testing.T) { bucketContract(t, newStores(t)) })
	t.Run("用户数据", func(t *testing.T) { userDataContract(t, newStores(t)) })
	t.Run("后台只读与收回日志", func(t *testing.T) { adminReadContract(t, newStores(t)) })
	t.Run("退款收回", func(t *testing.T) { reclaimContract(t, newStores(t)) })
	t.Run("退款与待处理", func(t *testing.T) { refundContract(t, newStores(t)) })
	t.Run("授予", func(t *testing.T) { awardContract(t, newStores(t)) })
	t.Run("兑换码", func(t *testing.T) { redeemContract(t, newStores(t)) })
	t.Run("优惠", func(t *testing.T) { promotionContract(t, newStores(t)) })
	t.Run("免费试用", func(t *testing.T) { trialContract(t, newStores(t)) })
	t.Run("已拥有与升级的时段", func(t *testing.T) { ownedContract(t, newStores(t)) })
}

func validProduct() *domain.Product {
	return &domain.Product{
		ID: id(), Code: "p_" + id()[24:], Kind: domain.ProductNonRenewing, Title: "Pro 月卡", Description: "说明", Period: "P1M",
		Grants: []domain.Grant{
			{Type: domain.GrantTier, Group: "plan", Level: 2, OnRefund: domain.RefundRevoke},
			{Type: domain.GrantQuota, Key: "credits", Amount: 5000, Kind: domain.BucketPeriod, Per: "P1M", OnRefund: domain.RefundRevokeRemaining},
		},
		PurchaseRequires: domain.Conditions{MinTier: &domain.Requirement{Group: "plan", MinTierLevel: 1}, Rules: []string{"old_user"}},
		Status:           domain.ProductActive, Version: 1,
	}
}

// productSearchContract 锁住后台商品列表的筛选语义：关键字匹配编码和名称、不区分大小写、% 和 _ 按字面匹配；按类型、按发放的
// 档位组过滤。
func productSearchContract(t *testing.T, s Stores) {
	ctx := t.Context()
	mk := func(code, title string, kind domain.ProductKind) *domain.Product {
		p := validProduct()
		p.Code, p.Title, p.Kind = code, title, kind
		if kind != domain.ProductNonRenewing {
			p.Period, p.Grants = "", []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 100, Kind: domain.BucketTopup}}
		}
		check(t, s.Catalog.CreateProduct(ctx, p))
		return p
	}
	underscore := mk("pro_card", "Pro 月卡", domain.ProductNonRenewing)
	mk("proxcard", "Max 月卡", domain.ProductNonRenewing)
	percent := mk("topup_100", "100% 充值", domain.ProductConsumable)
	mk("topup_50", "五十元充值", domain.ProductConsumable)
	team := mk("team_card", "团队月卡", domain.ProductNonRenewing)
	team.Grants[0].Group = "team"
	team.Status = domain.ProductDraft
	check(t, s.Catalog.UpdateProduct(ctx, team))
	pg, err := page.New(1, 10)
	check(t, err)
	codes := func(f domain.ProductFilter) []string {
		t.Helper()
		r, err := s.Catalog.ListProducts(ctx, f, page.Sort{Field: "code"}, pg)
		check(t, err)
		out := []string{}
		for _, p := range r.Items {
			out = append(out, p.Code)
		}
		if r.Total != len(out) {
			t.Fatalf("Total %d 与条数 %d 不一致", r.Total, len(out))
		}
		return out
	}
	for _, c := range []struct {
		name string
		f    domain.ProductFilter
		want []string
	}{
		{"名称不区分大小写", domain.ProductFilter{Keyword: "pRO 月"}, []string{underscore.Code}},
		{"编码不区分大小写", domain.ProductFilter{Keyword: "TOPUP"}, []string{"topup_100", "topup_50"}},
		{"_ 按字面匹配", domain.ProductFilter{Keyword: "o_c"}, []string{underscore.Code}},
		{"% 按字面匹配", domain.ProductFilter{Keyword: "0%"}, []string{percent.Code}},
		{"按类型过滤", domain.ProductFilter{Kind: []domain.ProductKind{domain.ProductConsumable}}, []string{"topup_100", "topup_50"}},
		{"关键字和类型同时生效", domain.ProductFilter{Keyword: "card", Kind: []domain.ProductKind{domain.ProductConsumable}}, []string{}},
		{"按档位组过滤", domain.ProductFilter{TierGroup: "plan"}, []string{underscore.Code, "proxcard"}},
		{"档位组和状态同时生效", domain.ProductFilter{TierGroup: "team", Status: []domain.ProductStatus{domain.ProductActive}}, []string{}},
		{"别的档位组", domain.ProductFilter{TierGroup: "team"}, []string{"team_card"}},
	} {
		if got := codes(c.f); !slices.Equal(got, c.want) {
			t.Errorf("%s：%v, want %v", c.name, got, c.want)
		}
	}
}

func productContract(t *testing.T, s Stores) {
	ctx := t.Context()
	p := validProduct()
	check(t, s.Catalog.CreateProduct(ctx, p))
	if p.CreatedAt.IsZero() || p.UpdatedAt.IsZero() {
		t.Fatal("CreateProduct 回填 created_at、updated_at")
	}
	got, err := s.Catalog.GetProduct(ctx, p.ID)
	check(t, err)
	same(t, "商品", p, got)

	dup := validProduct()
	dup.Code = p.Code
	wantErr(t, s.Catalog.CreateProduct(ctx, dup), domain.ErrProductCodeTaken)
	_, err = s.Catalog.GetProduct(ctx, id())
	wantErr(t, err, domain.ErrProductNotFound)
	byCode, err := s.Catalog.ProductByCode(ctx, p.Code)
	check(t, err)
	same(t, "按编码读", p, byCode)
	_, err = s.Catalog.ProductByCode(ctx, "missing")
	wantErr(t, err, domain.ErrProductNotFound)

	got.Title, got.PurchaseRequires = "新名称", domain.Conditions{}
	check(t, s.Catalog.UpdateProduct(ctx, got))
	if got.Version != 2 {
		t.Fatalf("修改后版本 = %d", got.Version)
	}
	again, err := s.Catalog.GetProduct(ctx, p.ID)
	check(t, err)
	if again.Title != "新名称" || again.PurchaseRequires.MinTier != nil || again.PurchaseRequires.Rules != nil || again.Version != 2 {
		t.Fatalf("修改后读回 = %+v", again)
	}
	stale := *again
	stale.Version = 1
	wantErr(t, s.Catalog.UpdateProduct(ctx, &stale), domain.ErrProductConflict)
	missing := validProduct()
	wantErr(t, s.Catalog.UpdateProduct(ctx, missing), domain.ErrProductNotFound)

	other := validProduct()
	other.Kind, other.Status, other.Code = domain.ProductConsumable, domain.ProductDraft, "a_first"
	check(t, s.Catalog.CreateProduct(ctx, other))
	byIDs, err := s.Catalog.ProductsByIDs(ctx, []string{p.ID, id(), other.ID})
	check(t, err)
	if len(byIDs) != 2 {
		t.Fatalf("不存在的 ID 不出现在结果中：%d", len(byIDs))
	}
	pg, err := page.New(1, 10)
	check(t, err)
	r, err := s.Catalog.ListProducts(ctx, domain.ProductFilter{Status: []domain.ProductStatus{domain.ProductDraft}}, page.Sort{Field: "code"}, pg)
	check(t, err)
	if r.Total != 1 || r.Items[0].ID != other.ID {
		t.Fatalf("按状态筛选：%+v", r)
	}
	r, err = s.Catalog.ListProducts(ctx, domain.ProductFilter{}, page.Sort{Field: "code"}, pg)
	check(t, err)
	if r.Total != 2 || r.Items[0].Code != "a_first" {
		t.Fatalf("按编码排序：%+v", r.Items)
	}
	r, err = s.Catalog.ListProducts(ctx, domain.ProductFilter{Keyword: "新名"}, page.Sort{Field: "created_at", Desc: true}, pg)
	check(t, err)
	if r.Total != 1 || r.Items[0].ID != p.ID {
		t.Fatalf("按名称搜索：%+v", r.Items)
	}
}

func validListing(productID string) *domain.Listing {
	start := base
	return &domain.Listing{
		ID: id(), ProductID: productID, Channel: "apple", ChannelApp: "app1",
		ExternalRef: map[string]string{"productId": "pro.monthly." + id()[24:]}, PriceSource: domain.PriceChannel,
		Audience: domain.Conditions{Platforms: []string{"ios"}, OS: []string{"ios"}, MinVersion: "1.2", MaxVersion: "9"},
		StartsAt: &start, EndsAt: ptr(base.Add(time.Hour)), Sort: 3, Status: domain.ListingActive,
		Prices:  []domain.Price{{Currency: "CNY", AmountCents: 6800}, {Currency: "USD", AmountCents: 999}},
		Version: 1,
	}
}

func listingContract(t *testing.T, s Stores) {
	ctx := t.Context()
	productID := id()
	l := validListing(productID)
	check(t, s.Catalog.CreateListing(ctx, l))
	got, err := s.Catalog.GetListing(ctx, l.ID)
	check(t, err)
	same(t, "上架项", l, got)
	_, err = s.Catalog.GetListing(ctx, id())
	wantErr(t, err, domain.ErrListingNotFound)

	dup := validListing(id())
	dup.ExternalRef = l.ExternalRef
	wantErr(t, s.Catalog.CreateListing(ctx, dup), domain.ErrListingTaken)
	dup.ChannelApp = "app2"
	check(t, s.Catalog.CreateListing(ctx, dup))

	// 我方定价的上架项没有渠道商品标识，同一渠道可以有多个。
	for i := range 2 {
		m := &domain.Listing{ID: id(), ProductID: productID, Channel: "wechatpay", PriceSource: domain.PriceMerchant,
			Status: domain.ListingDraft, Sort: i, Prices: []domain.Price{{Currency: "CNY", AmountCents: 100}}, Version: 1}
		check(t, s.Catalog.CreateListing(ctx, m))
	}
	ls, err := s.Catalog.ListingsByProduct(ctx, productID)
	check(t, err)
	if len(ls) != 3 || ls[0].Sort != 0 || ls[2].ID != l.ID {
		t.Fatalf("按 sort 排序：%+v", ls)
	}
	active, err := s.Catalog.ActiveListings(ctx)
	check(t, err)
	if len(active) != 2 {
		t.Fatalf("只返回 active 的上架项：%d", len(active))
	}
	many, err := s.Catalog.ListingsByProducts(ctx, []string{productID, dup.ProductID, id()})
	check(t, err)
	if len(many) != 4 || len(many[0].Prices) == 0 {
		t.Fatalf("按多个商品取上架项：%+v", many)
	}
	none, err := s.Catalog.ListingsByProducts(ctx, nil)
	check(t, err)
	if len(none) != 0 {
		t.Fatalf("没有商品时为空：%+v", none)
	}

	got.Prices = []domain.Price{{Currency: "EUR", AmountCents: 899}}
	got.Status, got.StartsAt = domain.ListingArchived, nil
	check(t, s.Catalog.UpdateListing(ctx, got))
	again, err := s.Catalog.GetListing(ctx, l.ID)
	check(t, err)
	if again.Version != 2 || len(again.Prices) != 1 || again.Prices[0].Currency != "EUR" || again.StartsAt != nil || again.Status != domain.ListingArchived {
		t.Fatalf("修改后价格整体替换：%+v", again)
	}
	stale := *again
	stale.Version = 1
	wantErr(t, s.Catalog.UpdateListing(ctx, &stale), domain.ErrListingConflict)
	stale.ID = id()
	wantErr(t, s.Catalog.UpdateListing(ctx, &stale), domain.ErrListingNotFound)
}

func meterContract(t *testing.T, s Stores) {
	ctx := t.Context()
	old := &domain.Rate{ID: id(), MeterCode: "chat_tokens", Credits: 3, PerUnits: 1000, EffectiveFrom: base}
	special := &domain.Rate{ID: id(), MeterCode: "chat_tokens", TierLevel: ptr(2), Credits: 2, PerUnits: 1000, EffectiveFrom: base.Add(time.Hour)}
	check(t, s.Meters.CreateRate(ctx, old))
	check(t, s.Meters.CreateRate(ctx, special))
	check(t, s.Meters.CreateRate(ctx, &domain.Rate{ID: id(), MeterCode: "images", Credits: 10, PerUnits: 1, EffectiveFrom: base}))
	rates, err := s.Meters.Rates(ctx, "chat_tokens")
	check(t, err)
	if len(rates) != 2 {
		t.Fatalf("只返回这个计量项的费率：%d", len(rates))
	}
	same(t, "费率", special, rates[0])
	same(t, "费率", old, rates[1])
}

func validOrder(userID string) *domain.Order {
	return &domain.Order{
		ID: id(), UserID: userID, ProductID: id(), ProductCode: "plan_pro_card", ListingID: id(), Channel: "wechatpay",
		ChannelApp: "wx1", Quantity: 2, ListAmountCents: 11600, AmountCents: 11600, Currency: "CNY", Status: domain.OrderPending,
		Origin: domain.OrderOriginClient, Ownership: domain.OwnershipPurchased, AmountKnown: true,
		PaymentScene: "native", ClientPayload: map[string]any{"prepay_id": "p1"}, ClientPayloadExpiresAt: ptr(base.Add(2 * time.Hour)),
		IdempotencyKey: id(), ClientPlatform: "web", ClientVersion: "abc",
		ExpiresAt: base.Add(30 * time.Minute),
	}
}

func orderContract(t *testing.T, s Stores) {
	ctx := t.Context()
	user := id()
	o := validOrder(user)
	o.PromotionID, o.PromotionCode, o.DiscountCents = id(), "LIVE", 1
	o.AmountCents--
	check(t, s.Orders.Create(ctx, o))
	got, err := s.Orders.Get(ctx, o.ID)
	check(t, err)
	same(t, "订单", o, got)
	byKey, err := s.Orders.GetByIdempotencyKey(ctx, user, o.IdempotencyKey)
	check(t, err)
	if byKey.ID != o.ID {
		t.Fatal("GetByIdempotencyKey")
	}
	_, err = s.Orders.GetByIdempotencyKey(ctx, id(), o.IdempotencyKey)
	wantErr(t, err, domain.ErrOrderNotFound)
	dup := validOrder(user)
	dup.IdempotencyKey = o.IdempotencyKey
	wantErr(t, s.Orders.Create(ctx, dup), domain.ErrIdempotencyKeyTaken)

	noPayload := validOrder(user)
	noPayload.ClientPayload, noPayload.ClientPayloadExpiresAt = nil, nil
	check(t, s.Orders.Create(ctx, noPayload))
	got, err = s.Orders.Get(ctx, noPayload.ID)
	check(t, err)
	if got.ClientPayload != nil || got.ClientPayloadExpiresAt != nil {
		t.Fatalf("没有预下单的订单没有调起参数：%+v", got)
	}
	if written, err := s.Orders.SetInvocation(ctx, noPayload.ID, domain.Invocation{Payload: map[string]any{"a": "b"},
		ExpiresAt: base.Add(5 * time.Minute), Payer: "openid-1", Sandbox: true}, base); err != nil || !written {
		t.Fatalf("pending 订单写入调起参数：%v %v", written, err)
	}
	got, err = s.Orders.Get(ctx, noPayload.ID)
	check(t, err)
	if got.ClientPayload["a"] != "b" || got.ClientPayloadExpiresAt == nil || !got.ClientPayloadExpiresAt.Equal(base.Add(5*time.Minute)) ||
		got.Payer != "openid-1" || !got.Sandbox {
		t.Fatalf("SetInvocation 写入调起参数、付款人和环境：%+v", got)
	}

	if paid, err := s.Orders.HasPaid(ctx, user); err != nil || paid {
		t.Fatalf("只有待支付订单不算付过款：%v %v", paid, err)
	}
	paidAt := base.Add(time.Minute)
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		if _, err := s.Orders.Lock(ctx, o.ID); err != nil {
			return err
		}
		return s.Orders.MarkPaid(ctx, o.ID, "txn-1", paidAt, domain.FulfillmentDelivered)
	}))
	if paid, err := s.Orders.HasPaid(ctx, user); err != nil || !paid {
		t.Fatalf("有一笔付款成功的订单就算付过款：%v %v", paid, err)
	}
	if paid, err := s.Orders.HasPaid(ctx, id()); err != nil || paid {
		t.Fatalf("别人的订单不算：%v %v", paid, err)
	}
	got, err = s.Orders.Get(ctx, o.ID)
	check(t, err)
	if got.Status != domain.OrderPaid || got.ChannelTxnID != "txn-1" || !got.PaidAt.Equal(paidAt) ||
		got.Fulfillment != domain.FulfillmentDelivered || got.DeliveryConfirmedAt != nil {
		t.Fatalf("MarkPaid 同时写入发放结果：%+v", got)
	}
	if written, err := s.Orders.SetInvocation(ctx, o.ID, domain.Invocation{Payload: map[string]any{"late": true}, ExpiresAt: base.Add(time.Hour)}, base); err != nil || written {
		t.Fatalf("不是 pending 的订单不写，返回 false：%v %v", written, err)
	}
	tooLate := validOrder(id())
	tooLate.ClientPayload, tooLate.ClientPayloadExpiresAt = nil, nil
	check(t, s.Orders.Create(ctx, tooLate))
	if written, err := s.Orders.SetInvocation(ctx, tooLate.ID, domain.Invocation{Payload: map[string]any{"a": "b"}, ExpiresAt: tooLate.ExpiresAt},
		tooLate.ExpiresAt); err != nil || written {
		t.Fatalf("订单剩下的有效期不够时不写：%v %v", written, err)
	}
	if written, err := s.Orders.SetInvocation(ctx, tooLate.ID, domain.Invocation{Payload: map[string]any{"a": "b"}, ExpiresAt: base.Add(time.Minute)},
		base.Add(2*time.Minute)); err != nil || written {
		t.Fatalf("订单还够、参数自己剩下的有效期不够时也不写：%v %v", written, err)
	}
	if got, _ = s.Orders.Get(ctx, o.ID); got.ClientPayload["late"] != nil {
		t.Fatal("SetClientPayload 只对 pending 订单生效")
	}

	wantErr(t, s.Orders.MarkPaid(ctx, noPayload.ID, "txn-1", paidAt, domain.FulfillmentDelivered), domain.ErrChannelTxnTaken)
	wantErr(t, s.Orders.MarkPaid(ctx, id(), "txn-2", paidAt, domain.FulfillmentDelivered), domain.ErrOrderNotFound)

	for range 3 {
		check(t, s.Orders.Create(ctx, validOrder(user)))
	}
	check(t, s.Orders.Create(ctx, validOrder(id())))
	seen := map[string]bool{}
	cursor := ""
	for range 10 {
		items, next, err := s.Orders.PageByUser(ctx, user, cursor, 2)
		check(t, err)
		for _, it := range items {
			if seen[it.ID] || it.UserID != user {
				t.Fatalf("分页重复或混入别人的订单：%s", it.ID)
			}
			seen[it.ID] = true
		}
		if cursor = next; cursor == "" {
			break
		}
	}
	if len(seen) != 5 {
		t.Fatalf("分页取全用户的 5 笔订单：%d", len(seen))
	}
	_, _, err = s.Orders.PageByUser(ctx, user, "not-a-cursor", 2)
	wantErr(t, err, domain.ErrInvalidCursor)
	// limit 不合法时按默认条数，不越界。
	for _, limit := range []int{0, -1, domain.MaxListLimit + 1} {
		all, _, err := s.Orders.PageByUser(ctx, user, "", limit)
		check(t, err)
		if len(all) != 5 {
			t.Fatalf("PageByUser(limit=%d) = %d 条", limit, len(all))
		}
	}
}

// edgeContract 锁住 fake 和 Postgres 容易不一致的边界：不存在的行、重复的键、对已完成状态的重复写。
func edgeContract(t *testing.T, s Stores) {
	ctx := t.Context()
	user := id()

	// SaveState：快照总是先由 LockState 建好，不存在就是调用方的缺陷，报错而不是悄悄插入。
	if err := s.Entitlements.SaveState(ctx, &domain.EntitlementState{UserID: user, Type: domain.EntitlementTier, Name: "plan", Level: 1, Version: 1}); err == nil {
		t.Error("SaveState 对不存在的快照应当报错")
	}

	// SetClientPayload：订单不存在返回 ErrOrderNotFound。
	_, missingErr := s.Orders.SetInvocation(ctx, id(), domain.Invocation{Payload: map[string]any{"a": 1}, ExpiresAt: base}, base)
	wantErr(t, missingErr, domain.ErrOrderNotFound)

	// InsertDebt：同一笔用量只有一条欠额，重复插入报错。
	usageID := id()
	check(t, s.Quota.InsertDebt(ctx, &domain.Debt{UsageID: usageID, UserID: user, Key: "credits", Amount: 3, Remaining: 3}))
	if err := s.Quota.InsertDebt(ctx, &domain.Debt{UsageID: usageID, UserID: user, Key: "credits", Amount: 5, Remaining: 5}); err == nil {
		t.Error("InsertDebt 同一 usage_id 重复插入应当报错")
	}
	if totals, err := s.Quota.DebtTotals(ctx, user); err != nil || totals["credits"] != 3 {
		t.Errorf("重复插入不覆盖原来的欠额：%v %v", totals, err)
	}

	// MarkPaid：已支付的订单什么也不做，不检查交易号（Service 在锁住订单后已经判断过）。
	a, b := validOrder(user), validOrder(user)
	check(t, s.Orders.Create(ctx, a))
	check(t, s.Orders.Create(ctx, b))
	check(t, s.Orders.MarkPaid(ctx, a.ID, "txn-a", base, domain.FulfillmentDelivered))
	check(t, s.Orders.MarkPaid(ctx, b.ID, "txn-b", base, domain.FulfillmentDelivered))
	check(t, s.Orders.MarkPaid(ctx, b.ID, "txn-a", base, domain.FulfillmentDelivered))
	if got, _ := s.Orders.Get(ctx, b.ID); got.ChannelTxnID != "txn-b" {
		t.Errorf("已支付的订单不改交易号：%s", got.ChannelTxnID)
	}
}

// deliveryContract 是发放结果和向渠道确认发货的记录。
func deliveryContract(t *testing.T, s Stores) {
	ctx := t.Context()
	user := id()
	early, late, undeliverable, other, pending := validOrder(user), validOrder(user), validOrder(user), validOrder(user), validOrder(user)
	for _, o := range []*domain.Order{early, late, undeliverable, pending} {
		o.Channel = "wechatxpay"
	}
	for _, o := range []*domain.Order{early, late, undeliverable, other, pending} {
		check(t, s.Orders.Create(ctx, o))
	}
	check(t, s.Orders.MarkPaid(ctx, late.ID, "txn-late", base.Add(time.Minute), domain.FulfillmentDelivered))
	check(t, s.Orders.MarkPaid(ctx, early.ID, "txn-early", base, domain.FulfillmentDelivered))
	check(t, s.Orders.MarkPaid(ctx, undeliverable.ID, "txn-x", base, domain.FulfillmentUndeliverable))
	check(t, s.Orders.MarkPaid(ctx, other.ID, "txn-other", base, domain.FulfillmentDelivered))

	ids, err := s.Orders.UnconfirmedDeliveries(ctx, []string{"wechatxpay"}, base.Add(time.Minute), base.Add(time.Hour), 10)
	check(t, err)
	if len(ids) != 2 || ids[0].ID != early.ID || ids[1].ID != late.ID {
		t.Fatalf("只取本渠道发放了、没确认、入账不晚于时限的订单，按入账时间排序：%v", ids)
	}
	if ids, _ = s.Orders.UnconfirmedDeliveries(ctx, []string{"wechatxpay"}, base.Add(time.Minute), base.Add(time.Hour), 1); len(ids) != 1 {
		t.Fatal("UnconfirmedDeliveries 遵守 limit")
	}
	if ids, _ = s.Orders.UnconfirmedDeliveries(ctx, []string{"wechatxpay"}, base.Add(-time.Second), base.Add(time.Hour), 10); len(ids) != 0 {
		t.Fatal("入账晚于时限的不取")
	}

	at := base.Add(2 * time.Minute)
	check(t, s.Orders.MarkDeliveryConfirmed(ctx, early.ID, at))
	check(t, s.Orders.MarkDeliveryConfirmed(ctx, early.ID, at.Add(time.Hour)))
	check(t, s.Orders.MarkDeliveryConfirmed(ctx, undeliverable.ID, at))
	check(t, s.Orders.MarkDeliveryConfirmed(ctx, pending.ID, at))
	if got, _ := s.Orders.Get(ctx, early.ID); got.DeliveryConfirmedAt == nil || !got.DeliveryConfirmedAt.Equal(at) {
		t.Fatalf("记下确认时刻，已记过的不改：%+v", got.DeliveryConfirmedAt)
	}
	for _, o := range []*domain.Order{undeliverable, pending} {
		if got, _ := s.Orders.Get(ctx, o.ID); got.DeliveryConfirmedAt != nil {
			t.Fatalf("没发放的订单不记确认发货：%s %q", got.Status, got.Fulfillment)
		}
	}
	if ids, _ = s.Orders.UnconfirmedDeliveries(ctx, []string{"wechatxpay"}, base.Add(time.Hour), base.Add(time.Hour), 10); len(ids) != 1 || ids[0].ID != late.ID {
		t.Fatalf("确认过的不再取：%v", ids)
	}

	// 核对失败退避：次数累加，退避中的不取，入账时清零。
	if n, err := s.Orders.ScheduleCheck(ctx, late.ID, base.Add(3*time.Hour)); err != nil || n != 1 {
		t.Fatalf("ScheduleCheck 第一次：%d %v", n, err)
	}
	if n, err := s.Orders.ScheduleCheck(ctx, late.ID, base.Add(2*time.Hour)); err != nil || n != 2 {
		t.Fatalf("ScheduleCheck 累加次数：%d %v", n, err)
	}
	if ids, _ = s.Orders.UnconfirmedDeliveries(ctx, []string{"wechatxpay"}, base.Add(time.Hour), base.Add(time.Hour), 10); len(ids) != 0 {
		t.Fatalf("退避中的不取：%v", ids)
	}
	if ids, _ = s.Orders.UnconfirmedDeliveries(ctx, []string{"wechatxpay"}, base.Add(time.Hour), base.Add(2*time.Hour), 10); len(ids) != 1 {
		t.Fatalf("到了再试的时刻再取：%v", ids)
	}
	if got, _ := s.Orders.Get(ctx, late.ID); got.CheckAttempts != 2 || got.NextCheckAt == nil || !got.NextCheckAt.Equal(base.Add(2*time.Hour)) {
		t.Fatalf("记下次数和下次时刻：%+v", got)
	}
	_, missing := s.Orders.ScheduleCheck(ctx, id(), base)
	wantErr(t, missing, domain.ErrOrderNotFound)
	if _, err := s.Orders.ScheduleCheck(ctx, pending.ID, base.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if due, _ := s.Orders.DueOrders(ctx, base.Add(time.Hour-time.Second), 10); slices.ContainsFunc(due, func(o *domain.Order) bool { return o.ID == pending.ID }) {
		t.Fatal("DueOrders 不取退避中的订单")
	}
	check(t, s.Orders.MarkPaid(ctx, pending.ID, "txn-pending", base, domain.FulfillmentDelivered))
	if got, _ := s.Orders.Get(ctx, pending.ID); got.CheckAttempts != 0 || got.NextCheckAt != nil {
		t.Fatalf("入账时清零：%+v", got)
	}
}

func closeContract(t *testing.T, s Stores) {
	ctx := t.Context()
	user := id()
	early, late, paid := validOrder(user), validOrder(user), validOrder(user)
	early.ExpiresAt, late.ExpiresAt, paid.ExpiresAt = base, base.Add(time.Hour), base
	for _, o := range []*domain.Order{late, early, paid} {
		check(t, s.Orders.Create(ctx, o))
	}
	check(t, s.Orders.MarkPaid(ctx, paid.ID, "txn-paid", base, domain.FulfillmentDelivered))

	due, err := s.Orders.DueOrders(ctx, base.Add(time.Hour), 10)
	check(t, err)
	if len(due) != 2 || due[0].ID != early.ID || due[1].ID != late.ID {
		t.Fatalf("DueOrders 只取到期的 pending 订单，按到期时间排序：%d", len(due))
	}
	if due, _ = s.Orders.DueOrders(ctx, base.Add(time.Hour), 1); len(due) != 1 {
		t.Fatal("DueOrders 遵守 limit")
	}
	if due, _ = s.Orders.DueOrders(ctx, base.Add(-time.Second), 10); len(due) != 0 {
		t.Fatal("没到期的不取")
	}

	closedAt := base.Add(2 * time.Hour)
	ok, err := s.Orders.MarkClosed(ctx, early.ID, closedAt)
	check(t, err)
	got, _ := s.Orders.Get(ctx, early.ID)
	if !ok || got.Status != domain.OrderClosed || got.ClosedAt == nil || !got.ClosedAt.Equal(closedAt) {
		t.Fatalf("MarkClosed：%v %+v", ok, got)
	}
	if ok, err = s.Orders.MarkClosed(ctx, paid.ID, closedAt); err != nil || ok {
		t.Fatalf("已支付的订单不关：%v %v", ok, err)
	}
	if ok, _ = s.Orders.MarkClosed(ctx, early.ID, closedAt); ok {
		t.Fatal("已关闭的再关返回 false")
	}
	// 关单后收到支付照常入账。
	check(t, s.Orders.MarkPaid(ctx, early.ID, "txn-late", closedAt, domain.FulfillmentDelivered))
	if got, _ = s.Orders.Get(ctx, early.ID); got.Status != domain.OrderPaid {
		t.Fatalf("closed → paid：%+v", got)
	}
}

func channelNotificationContract(t *testing.T, s Stores) {
	ctx := t.Context()
	paid := &domain.ChannelNotification{
		ID: id(), Channel: "wechatpay", Status: domain.NotificationPending, ReceivedAt: base,
		Notification: domain.Notification{NotificationID: "evt-1", OrderNumber: domain.OrderNumber(id()),
			Payment: &domain.PaymentResult{ChannelTxnID: "txn-1", AmountCents: 5800, Currency: "CNY", PaidAt: base}},
	}
	inserted, err := s.Notifications.InsertNotification(ctx, paid)
	check(t, err)
	if !inserted {
		t.Fatal("InsertNotification 新通知返回 true")
	}
	dup := *paid
	dup.ID = id()
	if inserted, err = s.Notifications.InsertNotification(ctx, &dup); err != nil || inserted {
		t.Fatalf("同一 (渠道, NotificationID) 再入库返回 false：%v %v", inserted, err)
	}
	other := dup
	other.ID, other.Channel = id(), "alipay"
	if inserted, err = s.Notifications.InsertNotification(ctx, &other); err != nil || !inserted {
		t.Fatalf("NotificationID 按渠道区分：%v %v", inserted, err)
	}
	bare := &domain.ChannelNotification{ID: id(), Channel: "wechatpay", Status: domain.NotificationPending, ReceivedAt: base,
		Notification: domain.Notification{NotificationID: "evt-2"}}
	_, err = s.Notifications.InsertNotification(ctx, bare)
	check(t, err)

	var got *domain.ChannelNotification
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		var err error
		got, err = s.Notifications.LockNotification(ctx, paid.ID)
		return err
	}))
	utc(got.Notification.Payment)
	same(t, "支付", paid.Notification.Payment, got.Notification.Payment)
	if got.Channel != "wechatpay" || got.Notification.NotificationID != "evt-1" || got.Notification.OrderNumber != paid.Notification.OrderNumber ||
		got.Status != domain.NotificationPending || !got.ReceivedAt.Equal(base) || got.ProcessedAt != nil {
		t.Fatalf("LockNotification：%+v", got)
	}
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		var err error
		got, err = s.Notifications.LockNotification(ctx, bare.ID)
		return err
	}))
	if got.Notification.Payment != nil {
		t.Fatal("没有支付的通知读回来 Payment 为 nil")
	}
	wantErr(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		_, err := s.Notifications.LockNotification(ctx, id())
		return err
	}), domain.ErrChannelNotificationNotFound)

	check(t, s.Notifications.FinishNotification(ctx, paid.ID, domain.NotificationDone, "", base.Add(time.Hour)))
	check(t, s.Notifications.FinishNotification(ctx, bare.ID, domain.NotificationFailed, "order not found", base.Add(time.Hour)))
	check(t, s.Notifications.FinishNotification(ctx, other.ID, domain.NotificationDone, "", base.Add(3*time.Hour)))
	wantErr(t, s.Notifications.FinishNotification(ctx, id(), domain.NotificationDone, "", base), domain.ErrChannelNotificationNotFound)
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		var err error
		got, err = s.Notifications.LockNotification(ctx, bare.ID)
		return err
	}))
	if got.Status != domain.NotificationFailed || got.Error != "order not found" || got.ProcessedAt == nil {
		t.Fatalf("FinishNotification：%+v", got)
	}

	n, err := s.Notifications.PurgeNotifications(ctx, base.Add(2*time.Hour), 10)
	check(t, err)
	if n != 1 {
		t.Fatalf("PurgeNotifications 只删 before 之前处理完的 done：%d", n)
	}
	wantErr(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		_, err := s.Notifications.LockNotification(ctx, paid.ID)
		return err
	}), domain.ErrChannelNotificationNotFound)
	if n, _ = s.Notifications.PurgeNotifications(ctx, base.Add(4*time.Hour), 0); n != 0 {
		t.Fatal("PurgeNotifications 遵守 limit")
	}
}

func entitlementContract(t *testing.T, s Stores) {
	ctx := t.Context()
	user := id()
	seg := &domain.Segment{ID: id(), ProductID: id(), UserID: user, Type: domain.EntitlementTier, Name: "plan", Level: 2, SourceType: domain.SourceOrder,
		SourceID: id(), StartsAt: base, EndsAt: ptr(base.Add(time.Hour))}
	check(t, s.Entitlements.InsertSegment(ctx, seg))
	forever := &domain.Segment{ID: id(), ProductID: id(), UserID: user, Type: domain.EntitlementFeature, Name: "export", Level: 1, SourceType: domain.SourceOrder,
		SourceID: id(), StartsAt: base}
	check(t, s.Entitlements.InsertSegment(ctx, forever))
	segs, err := s.Entitlements.Segments(ctx, user, domain.EntitlementTier, "plan")
	check(t, err)
	if len(segs) != 1 {
		t.Fatalf("Segments 只返回这个权益的时段：%d", len(segs))
	}
	same(t, "时段", seg, segs[0])
	segs, err = s.Entitlements.Segments(ctx, user, domain.EntitlementFeature, "export")
	check(t, err)
	same(t, "永久时段", forever, segs[0])

	var st *domain.EntitlementState
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		var err error
		if st, err = s.Entitlements.LockState(ctx, user, domain.EntitlementTier, "plan"); err != nil {
			return err
		}
		if st.Level != 0 || st.Version != 0 || st.ValidUntil != nil {
			t.Errorf("没有快照时建一行级别 0、版本 0：%+v", st)
		}
		st.Level, st.Version, st.ValidUntil = 2, 1, ptr(base.Add(time.Hour))
		return s.Entitlements.SaveState(ctx, st)
	}))
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		again, err := s.Entitlements.LockState(ctx, user, domain.EntitlementTier, "plan")
		if err != nil {
			return err
		}
		if again.Level != 2 || again.Version != 1 || !again.ValidUntil.Equal(base.Add(time.Hour)) {
			t.Errorf("再次锁定读到保存的快照：%+v", again)
		}
		_, err = s.Entitlements.LockState(ctx, user, domain.EntitlementFeature, "export")
		return err
	}))
	states, err := s.Entitlements.States(ctx, user)
	check(t, err)
	if len(states) != 2 || states[0].Type != domain.EntitlementFeature || states[1].Name != "plan" {
		t.Fatalf("States 按种类、名字排序：%+v", states)
	}
	due, err := s.Entitlements.DueStates(ctx, base.Add(time.Hour-time.Second), 10)
	check(t, err)
	if len(due) != 0 {
		t.Fatalf("还没到 valid_until：%+v", due)
	}
	due, err = s.Entitlements.DueStates(ctx, base.Add(time.Hour), 10)
	check(t, err)
	if len(due) != 1 || due[0].Name != "plan" {
		t.Fatalf("valid_until 已到（含等于）：%+v", due)
	}
}

func allowanceContract(t *testing.T, s Stores) {
	ctx := t.Context()
	user := id()
	a := &domain.Allowance{ID: id(), UserID: user, Key: "credits", Amount: 5000, Per: "P1M", SourceType: domain.SourceOrder, SourceID: id(),
		AnchorAt: base, Issued: 0, NextAt: base, EndsAt: base.AddDate(0, 2, 0)}
	check(t, s.Quota.CreateAllowance(ctx, a))
	var locked *domain.Allowance
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		var err error
		locked, err = s.Quota.LockAllowance(ctx, a.ID)
		return err
	}))
	same(t, "发放计划", a, locked)
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		_, err := s.Quota.LockAllowance(ctx, id())
		wantErr(t, err, domain.ErrAllowanceNotFound)
		return nil
	}))

	future := &domain.Allowance{ID: id(), UserID: user, Key: "credits", Amount: 1, Per: "P1M", SourceType: domain.SourceOrder, SourceID: id(),
		AnchorAt: base.Add(time.Hour), NextAt: base.Add(time.Hour), EndsAt: base.AddDate(0, 1, 0)}
	suspended := &domain.Allowance{ID: id(), UserID: user, Key: "credits", Amount: 1, Per: "P1M", SourceType: domain.SourceOrder, SourceID: id(),
		AnchorAt: base, NextAt: base, EndsAt: base.AddDate(0, 1, 0), Suspended: true}
	ended := &domain.Allowance{ID: id(), UserID: user, Key: "credits", Amount: 1, Per: "P1M", SourceType: domain.SourceOrder, SourceID: id(),
		AnchorAt: base.AddDate(0, -1, 0), Issued: 1, NextAt: base, EndsAt: base}
	for _, x := range []*domain.Allowance{future, suspended, ended} {
		check(t, s.Quota.CreateAllowance(ctx, x))
	}
	ids, err := s.Quota.DueAllowances(ctx, base, 10)
	check(t, err)
	if len(ids) != 1 || ids[0] != a.ID {
		t.Fatalf("只返回到期、未暂停、未结束的计划：%v", ids)
	}

	locked.Issued, locked.NextAt, locked.EndsAt = 1, base.AddDate(0, 1, 0), base.AddDate(0, 3, 0)
	check(t, s.Quota.SaveAllowance(ctx, locked))
	ids, err = s.Quota.DueAllowances(ctx, base, 10)
	check(t, err)
	if len(ids) != 0 {
		t.Fatalf("推进后不再到期：%v", ids)
	}
}

func bucketContract(t *testing.T, s Stores) {
	ctx := t.Context()
	user := id()
	src := id()
	b := &domain.Bucket{ID: id(), UserID: user, Key: "credits", Kind: domain.BucketPeriod, SourceType: domain.SourceAllowance, SourceID: src,
		PeriodStart: ptr(base), Granted: 100, Remaining: 100, StartsAt: base, ExpiresAt: ptr(base.AddDate(0, 1, 0))}
	ok, err := s.Quota.InsertBucket(ctx, b)
	check(t, err)
	if !ok {
		t.Fatal("首次入账")
	}
	dup := *b
	dup.ID = id()
	if ok, err := s.Quota.InsertBucket(ctx, &dup); err != nil || ok {
		t.Fatalf("同一计划同一周期再入账返回 false：%v %v", ok, err)
	}
	topup := &domain.Bucket{ID: id(), UserID: user, Key: "credits", Kind: domain.BucketTopup, SourceType: domain.SourceOrder, SourceID: id(),
		Granted: 50, Remaining: 50, StartsAt: base}
	frozen := &domain.Bucket{ID: id(), UserID: user, Key: "credits", Kind: domain.BucketAddon, SourceType: domain.SourceOrder, SourceID: id(),
		Granted: 10, Remaining: 10, StartsAt: base, FrozenAt: ptr(base.Add(time.Hour))}
	revoked := &domain.Bucket{ID: id(), UserID: user, Key: "credits", Kind: domain.BucketAddon, SourceType: domain.SourceOrder, SourceID: id(),
		Granted: 10, Remaining: 10, StartsAt: base, RevokedAt: ptr(base)}
	otherKey := &domain.Bucket{ID: id(), UserID: user, Key: "images", Kind: domain.BucketAddon, SourceType: domain.SourceOrder, SourceID: id(),
		Granted: 5, Remaining: 5, StartsAt: base}
	for _, x := range []*domain.Bucket{topup, frozen, revoked, otherKey} {
		if ok, err := s.Quota.InsertBucket(ctx, x); err != nil || !ok {
			t.Fatalf("一次性的桶没有周期约束：%v %v", ok, err)
		}
	}
	usable := func(at time.Time) map[string]bool {
		t.Helper()
		out := map[string]bool{}
		check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
			if err := s.Quota.LockAccount(ctx, user, "credits"); err != nil {
				return err
			}
			bs, err := s.Quota.UsableBuckets(ctx, user, "credits", at)
			for _, x := range bs {
				out[x.ID] = true
				if x.ID == b.ID {
					same(t, "额度桶", b, x)
				}
			}
			return err
		}))
		return out
	}
	if u := usable(base.Add(-time.Second)); len(u) != 0 {
		t.Fatalf("开始之前不可用：%v", u)
	}
	if u := usable(base); len(u) != 3 || !u[b.ID] || !u[topup.ID] || !u[frozen.ID] {
		t.Fatalf("开始时可用（不含已收回、别的 key）：%v", u)
	}
	if u := usable(base.Add(time.Hour)); len(u) != 2 || u[frozen.ID] {
		t.Fatalf("冻结时刻及之后发生的用量不能扣冻结的桶：%v", u)
	}
	if u := usable(base.AddDate(0, 1, 0)); len(u) != 1 || !u[topup.ID] {
		t.Fatalf("到期时刻不可用，永久的桶仍可用：%v", u)
	}
	check(t, s.Quota.SetBucketRemaining(ctx, topup.ID, 0))
	all, err := s.Quota.Buckets(ctx, user, base)
	check(t, err)
	if len(all) != 3 {
		t.Fatalf("Buckets 不含已用完、已收回的，含全部 key：%d", len(all))
	}
	all, err = s.Quota.Buckets(ctx, user, base.AddDate(0, 1, 0))
	check(t, err)
	if len(all) != 2 {
		t.Fatalf("Buckets 不含已到期的：%d", len(all))
	}

	u := &domain.Usage{UsageID: id(), UserID: user, Key: "credits", Meter: "chat_tokens", Quantity: 1500, RateID: id(), Amount: 5, Overdraft: 2, OccurredAt: base}
	ok, err = s.Quota.InsertUsage(ctx, u)
	check(t, err)
	if !ok || u.CreatedAt.IsZero() {
		t.Fatal("首次写入用量")
	}
	if ok, err := s.Quota.InsertUsage(ctx, u); err != nil || ok {
		t.Fatalf("同一个 usage_id 再写返回 false：%v %v", ok, err)
	}
	check(t, s.Quota.InsertAllocations(ctx, []domain.Allocation{{UsageID: u.UsageID, BucketID: b.ID, Amount: 3}}))
	check(t, s.Quota.InsertAllocations(ctx, nil))
	first := &domain.Debt{UsageID: u.UsageID, UserID: user, Key: "credits", Amount: 2, Remaining: 2}
	check(t, s.Quota.InsertDebt(ctx, first))
	u2 := &domain.Usage{UsageID: id(), UserID: user, Key: "credits", Meter: "chat_tokens", Quantity: 1, RateID: id(), Amount: 7, Overdraft: 7, OccurredAt: base}
	_, err = s.Quota.InsertUsage(ctx, u2)
	check(t, err)
	check(t, s.Quota.InsertDebt(ctx, &domain.Debt{UsageID: u2.UsageID, UserID: user, Key: "credits", Amount: 7, Remaining: 7}))
	check(t, s.Quota.InsertDebt(ctx, &domain.Debt{UsageID: id(), UserID: user, Key: "images", Amount: 1, Remaining: 1}))
	var debts []*domain.Debt
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		var err error
		debts, err = s.Quota.OpenDebts(ctx, user, "credits")
		return err
	}))
	if len(debts) != 2 || debts[0].UsageID != u.UsageID {
		t.Fatalf("欠额按产生先后：%+v", debts)
	}
	check(t, s.Quota.SetDebtRemaining(ctx, u.UsageID, 0))
	totals, err := s.Quota.DebtTotals(ctx, user)
	check(t, err)
	if len(totals) != 2 || totals["credits"] != 7 || totals["images"] != 1 {
		t.Fatalf("DebtTotals 只计未抵扣的：%v", totals)
	}

	items, next, err := s.Quota.PageUsages(ctx, user, "", 1)
	check(t, err)
	if len(items) != 1 || next == "" {
		t.Fatalf("第一页：%d %q", len(items), next)
	}
	rest, next2, err := s.Quota.PageUsages(ctx, user, next, 1)
	check(t, err)
	if len(rest) != 1 || next2 != "" || rest[0].UsageID == items[0].UsageID {
		t.Fatalf("第二页：%+v %q", rest, next2)
	}
	for _, x := range append(items, rest...) {
		if x.UsageID == u.UsageID {
			same(t, "用量", u, x)
		}
	}
	_, _, err = s.Quota.PageUsages(ctx, user, "nope", 1)
	wantErr(t, err, domain.ErrInvalidCursor)
	// limit 不合法时按默认条数，不越界。
	for _, limit := range []int{0, -1, domain.MaxListLimit + 1} {
		all, _, err := s.Quota.PageUsages(ctx, user, "", limit)
		check(t, err)
		if len(all) != 2 {
			t.Fatalf("PageUsages(limit=%d) = %d 条", limit, len(all))
		}
	}
}

func userDataContract(t *testing.T, s Stores) {
	ctx := t.Context()
	users := []string{
		"01900000-0000-7000-8000-000000000001", "01900000-0000-7000-8000-000000000002",
		"01900000-0000-7000-8000-000000000003", "01900000-0000-7000-8000-000000000004",
	}
	check(t, s.Entitlements.InsertSegment(ctx, &domain.Segment{ID: id(), ProductID: id(), UserID: users[0], Type: domain.EntitlementTier, Name: "plan", Level: 1,
		SourceType: domain.SourceOrder, SourceID: id(), StartsAt: base}))
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		_, err := s.Entitlements.LockState(ctx, users[1], domain.EntitlementTier, "plan")
		return err
	}))
	check(t, s.Quota.CreateAllowance(ctx, &domain.Allowance{ID: id(), UserID: users[2], Key: "credits", Amount: 1, Per: "P1M",
		SourceType: domain.SourceOrder, SourceID: id(), AnchorAt: base, NextAt: base, EndsAt: base.AddDate(0, 1, 0)}))
	_, err := s.Quota.InsertBucket(ctx, &domain.Bucket{ID: id(), UserID: users[3], Key: "credits", Kind: domain.BucketAddon,
		SourceType: domain.SourceOrder, SourceID: id(), Granted: 1, Remaining: 0, StartsAt: base})
	check(t, err)
	check(t, s.Quota.InsertDebt(ctx, &domain.Debt{UsageID: id(), UserID: users[3], Key: "credits", Amount: 1, Remaining: 0}))
	// 订单和用量是财务记录，不算要清理的用户数据。
	check(t, s.Orders.Create(ctx, validOrder("01900000-0000-7000-8000-000000000009")))
	inserted, err := s.Quota.InsertUsage(ctx, &domain.Usage{UsageID: id(), UserID: users[3], Key: "credits", Meter: "chat", Quantity: 1,
		RateID: id(), Amount: 1, OccurredAt: base})
	check(t, err)
	if !inserted {
		t.Fatal("InsertUsage")
	}

	ids, err := s.UserData.UserIDsAfter(ctx, "", 2)
	check(t, err)
	if len(ids) != 2 || ids[0] != users[0] || ids[1] != users[1] {
		t.Fatalf("第一批：%v", ids)
	}
	ids, err = s.UserData.UserIDsAfter(ctx, ids[1], 10)
	check(t, err)
	if len(ids) != 2 || ids[0] != users[2] || ids[1] != users[3] {
		t.Fatalf("第二批：%v", ids)
	}
	for _, u := range users {
		check(t, s.UserData.DeleteUserData(ctx, u))
	}
	check(t, s.UserData.DeleteUserData(ctx, users[0]))
	ids, err = s.UserData.UserIDsAfter(ctx, "", 10)
	check(t, err)
	if len(ids) != 0 {
		t.Fatalf("删除后没有剩余：%v", ids)
	}
	if us, _, err := s.Quota.PageUsages(ctx, users[3], "", 10); err != nil || len(us) != 1 {
		t.Fatalf("用量记录保留：%d %v", len(us), err)
	}
	if os, _, err := s.Orders.PageByUser(ctx, "01900000-0000-7000-8000-000000000009", "", 10); err != nil || len(os) != 1 {
		t.Fatalf("订单保留：%d %v", len(os), err)
	}
}

// RunUserDirectoryContract 是 domain.UserDirectory 的契约：内存替身和组合根里用 user 模块实现的适配器各跑一遍。
// setup 返回目录和其中一个正常的用户、一个已注销的用户。
func RunUserDirectoryContract(t *testing.T, setup func(t *testing.T) (dir domain.UserDirectory, active, deleted string)) {
	dir, active, deleted := setup(t)
	missing := id()
	got, err := dir.LiveUsers(t.Context(), []string{active, deleted, missing})
	check(t, err)
	if len(got) != 1 || !got[active] {
		t.Fatalf("只有仍然存在且没有注销的用户算数：%v", got)
	}
	empty, err := dir.LiveUsers(t.Context(), nil)
	check(t, err)
	if len(empty) != 0 {
		t.Fatalf("空列表：%v", empty)
	}
}

// reclaimContract 是退款收回用到的读写：按来源找时段、计划和桶，截断、删除时段，删除计划，收回桶。
func reclaimContract(t *testing.T, s Stores) {
	ctx := t.Context()
	user, order := id(), id()
	started := &domain.Segment{ID: id(), ProductID: id(), UserID: user, Type: domain.EntitlementTier, Name: "plan", Level: 2, SourceType: domain.SourceOrder,
		SourceID: order, StartsAt: base, EndsAt: ptr(base.AddDate(0, 1, 0))}
	feature := &domain.Segment{ID: id(), ProductID: id(), UserID: user, Type: domain.EntitlementFeature, Name: "export", Level: 1, SourceType: domain.SourceOrder,
		SourceID: order, StartsAt: base, EndsAt: ptr(base.AddDate(0, 1, 0))}
	later := &domain.Segment{ID: id(), ProductID: id(), UserID: user, Type: domain.EntitlementTier, Name: "plan", Level: 2, SourceType: domain.SourceOrder,
		SourceID: id(), StartsAt: base.AddDate(0, 2, 0), EndsAt: ptr(base.AddDate(0, 3, 0))}
	next := &domain.Segment{ID: id(), ProductID: id(), UserID: user, Type: domain.EntitlementTier, Name: "plan", Level: 2, SourceType: domain.SourceOrder,
		SourceID: id(), StartsAt: base.AddDate(0, 1, 0), EndsAt: ptr(base.AddDate(0, 2, 0))}
	other := &domain.Segment{ID: id(), ProductID: id(), UserID: id(), Type: domain.EntitlementTier, Name: "plan", Level: 2, SourceType: domain.SourceOrder,
		SourceID: id(), StartsAt: base.AddDate(0, 1, 0), EndsAt: ptr(base.AddDate(0, 2, 0))}
	for _, x := range []*domain.Segment{started, feature, later, next, other} {
		check(t, s.Entitlements.InsertSegment(ctx, x))
	}
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error { return s.Entitlements.LockUser(ctx, user) }))

	segs, err := s.Entitlements.SegmentsBySource(ctx, domain.SourceOrder, order)
	check(t, err)
	if len(segs) != 2 || segs[0].SourceID != order || segs[1].SourceID != order {
		t.Fatalf("SegmentsBySource 只返回这个来源的时段：%+v", segs)
	}
	pending, err := s.Entitlements.PendingSegments(ctx, user, base.AddDate(0, 1, 0).Add(-time.Second))
	check(t, err)
	if len(pending) != 2 || pending[0].ID != next.ID || pending[1].ID != later.ID {
		t.Fatalf("PendingSegments 是这个用户还没开始的时段，按开始时间排序：%+v", pending)
	}
	if pending, _ := s.Entitlements.PendingSegments(ctx, user, base.AddDate(0, 1, 0)); len(pending) != 1 {
		t.Fatalf("开始时刻等于 at 的不算还没开始：%+v", pending)
	}
	check(t, s.Entitlements.EndSegment(ctx, started.ID, base.Add(time.Hour)))
	check(t, s.Entitlements.DeleteSegment(ctx, later.ID))
	plan, err := s.Entitlements.Segments(ctx, user, domain.EntitlementTier, "plan")
	check(t, err)
	if len(plan) != 2 || plan[0].ID != started.ID || !plan[0].EndsAt.Equal(base.Add(time.Hour)) || plan[1].ID != next.ID {
		t.Fatalf("截断、删除之后：%+v", plan)
	}

	a := &domain.Allowance{ID: id(), UserID: user, Key: "credits", Amount: 5000, Per: "P1M", SourceType: domain.SourceOrder, SourceID: order,
		AnchorAt: base, NextAt: base, EndsAt: base.AddDate(0, 1, 0)}
	images := &domain.Allowance{ID: id(), UserID: user, Key: "images", Amount: 10, Per: "P1M", SourceType: domain.SourceOrder, SourceID: order,
		AnchorAt: base, NextAt: base, EndsAt: base.AddDate(0, 1, 0)}
	for _, x := range []*domain.Allowance{a, images} {
		check(t, s.Quota.CreateAllowance(ctx, x))
	}
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		as, err := s.Quota.AllowancesBySource(ctx, domain.SourceOrder, order)
		if err != nil {
			return err
		}
		if len(as) != 2 || as[0].ID > as[1].ID {
			t.Errorf("AllowancesBySource 按 ID 排序：%+v", as)
		}
		if err := s.Quota.DeleteAllowance(ctx, images.ID); err != nil {
			return err
		}
		as, err = s.Quota.AllowancesBySource(ctx, domain.SourceOrder, order)
		if len(as) != 1 || as[0].ID != a.ID {
			t.Errorf("删除之后：%+v", as)
		}
		return err
	}))

	period := &domain.Bucket{ID: id(), UserID: user, Key: "credits", Kind: domain.BucketPeriod, SourceType: domain.SourceAllowance, SourceID: a.ID,
		PeriodStart: ptr(base), Granted: 5000, Remaining: 5000, StartsAt: base, ExpiresAt: ptr(base.AddDate(0, 1, 0))}
	addon := &domain.Bucket{ID: id(), UserID: user, Key: "credits", Kind: domain.BucketAddon, SourceType: domain.SourceOrder, SourceID: order,
		Granted: 100, Remaining: 0, StartsAt: base}
	unrelated := &domain.Bucket{ID: id(), UserID: user, Key: "credits", Kind: domain.BucketAddon, SourceType: domain.SourceOrder, SourceID: id(),
		Granted: 100, Remaining: 100, StartsAt: base}
	for _, x := range []*domain.Bucket{period, addon, unrelated} {
		if ok, err := s.Quota.InsertBucket(ctx, x); err != nil || !ok {
			t.Fatalf("InsertBucket：%v %v", ok, err)
		}
	}
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		if err := s.Quota.LockAccount(ctx, user, "credits"); err != nil {
			return err
		}
		bs, err := s.Quota.BucketsBySources(ctx, domain.SourceOrder, []string{order})
		if err != nil {
			return err
		}
		if len(bs) != 1 || bs[0].ID != addon.ID {
			t.Errorf("BucketsBySources 含已用完的桶，只看来源：%+v", bs)
		}
		bs, err = s.Quota.BucketsBySources(ctx, domain.SourceAllowance, []string{a.ID, id()})
		if err != nil {
			return err
		}
		if len(bs) != 1 {
			t.Fatalf("按计划找周期额度的桶：%+v", bs)
		}
		same(t, "额度桶", period, bs[0])
		return s.Quota.RevokeBucket(ctx, period.ID, base.Add(time.Hour))
	}))
	bs, err := s.Quota.Buckets(ctx, user, base)
	check(t, err)
	if len(bs) != 1 || bs[0].ID != unrelated.ID {
		t.Fatalf("收回的桶不再计入余额：%+v", bs)
	}
}

// refundContract 是退款单、待处理记录和订单的已退金额。
func refundContract(t *testing.T, s Stores) {
	ctx := t.Context()
	user := id()
	o := &domain.Order{ID: id(), UserID: user, ProductID: id(), ProductCode: "p", ListingID: id(), Kind: domain.OrderKindRenewal, Channel: "wechatpay",
		Quantity: 1, ListAmountCents: 9800, AmountCents: 2710, Currency: "CNY", Status: domain.OrderPending, IdempotencyKey: id(), ExpiresAt: base,
		Origin: domain.OrderOriginClient, Ownership: domain.OwnershipPurchased, AmountKnown: true}
	check(t, s.Orders.Create(ctx, o))
	check(t, s.Orders.AddRefunded(ctx, o.ID, 1000))
	got, err := s.Orders.Get(ctx, o.ID)
	check(t, err)
	if got.Kind != domain.OrderKindRenewal || got.RefundedCents != 1000 {
		t.Fatalf("订单类型和已退金额：%+v", got)
	}
	wantErr(t, s.Orders.AddRefunded(ctx, id(), 1), domain.ErrOrderNotFound)

	staff := &domain.Refund{ID: id(), OrderID: o.ID, UserID: user, Channel: "wechatpay", AmountCents: 500, Currency: "CNY",
		Status: domain.RefundPending, Initiator: domain.RefundByStaff, StaffID: id(), Reason: "客服", IdempotencyKey: "k1", AmountKnown: true}
	check(t, s.Refunds.CreateRefund(ctx, staff))
	system := &domain.Refund{ID: id(), OrderID: o.ID, UserID: user, Channel: "wechatpay", AmountCents: 300, Currency: "CNY",
		Status: domain.RefundPending, Initiator: domain.RefundBySystem, IdempotencyKey: "system:x", AmountKnown: true}
	check(t, s.Refunds.CreateRefund(ctx, system))
	dup := *staff
	dup.ID = id()
	wantErr(t, s.Refunds.CreateRefund(ctx, &dup), domain.ErrRefundKeyTaken)
	byKey, err := s.Refunds.RefundByKey(ctx, o.ID, "k1")
	check(t, err)
	same(t, "退款", staff, byKey)
	byChannel := &domain.Refund{ID: id(), OrderID: o.ID, UserID: user, Channel: "wechatpay", AmountCents: 100, Currency: "CNY",
		Status: domain.RefundSucceeded, Initiator: domain.RefundByChannel, IdempotencyKey: "channel:wx-rf-1", ChannelRefundID: "wx-rf-1",
		AmountKnown: true, SucceededAt: ptr(base)}
	check(t, s.Refunds.CreateRefund(ctx, byChannel))
	found, err := s.Refunds.RefundByChannelRefundID(ctx, "wechatpay", "wx-rf-1")
	check(t, err)
	same(t, "按渠道退款单号查", byChannel, found)
	_, err = s.Refunds.RefundByChannelRefundID(ctx, "alipay", "wx-rf-1")
	wantErr(t, err, domain.ErrRefundNotFound)
	_, err = s.Refunds.RefundByKey(ctx, o.ID, "nope")
	wantErr(t, err, domain.ErrRefundNotFound)
	_, err = s.Refunds.GetRefund(ctx, id())
	wantErr(t, err, domain.ErrRefundNotFound)
	all, err := s.Refunds.RefundsByOrder(ctx, o.ID)
	check(t, err)
	if len(all) != 3 || all[0].ID != staff.ID || all[1].StaffID != "" || all[2].Initiator != domain.RefundByChannel {
		t.Fatalf("RefundsByOrder 按发起先后，系统发起的没有员工：%+v", all)
	}
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		r, err := s.Refunds.LockRefund(ctx, staff.ID)
		if err != nil {
			return err
		}
		at := base.Add(time.Minute)
		r.Status, r.ChannelRefundID, r.SucceededAt = domain.RefundSucceeded, "rf-1", &at
		return s.Refunds.SaveRefund(ctx, r)
	}))
	saved, err := s.Refunds.GetRefund(ctx, staff.ID)
	check(t, err)
	if saved.Status != domain.RefundSucceeded || saved.ChannelRefundID != "rf-1" || !saved.SucceededAt.Equal(base.Add(time.Minute)) {
		t.Fatalf("SaveRefund：%+v", saved)
	}
	reversedAt := base.Add(2 * time.Minute)
	saved.Status, saved.ReversedAt = domain.RefundReversed, &reversedAt
	reversed, err := s.Refunds.ReverseRefund(ctx, saved)
	check(t, err)
	if !reversed {
		t.Fatal("succeeded → reversed 应成功")
	}
	reversedAgain, err := s.Refunds.ReverseRefund(ctx, saved)
	check(t, err)
	if reversedAgain {
		t.Fatal("重复反转不能再次成功")
	}
	due, err := s.Refunds.DueRefunds(ctx, time.Now().Add(time.Hour), 10)
	check(t, err)
	if len(due) != 1 || due[0] != system.ID {
		t.Fatalf("DueRefunds 只要还没有结果的：%v", due)
	}
	if due, _ := s.Refunds.DueRefunds(ctx, time.Now().Add(-time.Hour), 10); len(due) != 0 {
		t.Fatalf("updated_at 晚于 before 的不要：%v", due)
	}

	first := &domain.Issue{ID: id(), Kind: domain.IssueRefundFailed, DedupeKey: "refund_failed:1", UserID: user, OrderID: o.ID, RefundID: system.ID,
		Detail: "x", Status: domain.IssueOpen}
	ok, err := s.Issues.RecordIssue(ctx, first)
	check(t, err)
	again := *first
	again.ID = id()
	if ok2, err := s.Issues.RecordIssue(ctx, &again); !ok || err != nil || ok2 {
		t.Fatalf("同一个 DedupeKey 只记一条：%v %v %v", ok, ok2, err)
	}
	bare := &domain.Issue{ID: id(), Kind: domain.IssueNotificationFailed, DedupeKey: "n:1", NotificationID: id(), Detail: "y", Status: domain.IssueOpen}
	_, err = s.Issues.RecordIssue(ctx, bare)
	check(t, err)
	firstPage, _ := page.New(1, 1)
	secondPage, _ := page.New(2, 1)
	open, err := s.Issues.PageIssues(ctx, domain.IssueFilter{Status: []domain.IssueStatus{domain.IssueOpen}}, firstPage)
	check(t, err)
	if len(open.Items) != 1 || open.Total != 2 {
		t.Fatalf("分页：%+v", open)
	}
	rest, err := s.Issues.PageIssues(ctx, domain.IssueFilter{Status: []domain.IssueStatus{domain.IssueOpen}}, secondPage)
	check(t, err)
	if len(rest.Items) != 1 || rest.Items[0].ID == open.Items[0].ID {
		t.Fatalf("下一页：%+v", rest)
	}
	check(t, s.Issues.ResolveIssue(ctx, first.ID, id(), "已退款", base))
	check(t, s.Issues.ResolveIssue(ctx, first.ID, id(), "重复处理也成功", base))
	resolved, err := s.Issues.PageIssues(ctx, domain.IssueFilter{Status: []domain.IssueStatus{domain.IssueResolved}}, secondPage)
	check(t, err)
	if len(resolved.Items) != 0 || resolved.Total != 1 {
		t.Fatalf("已处理总数不受页码影响：%+v", resolved)
	}
	allPage, _ := page.New(1, 10)
	resolved, err = s.Issues.PageIssues(ctx, domain.IssueFilter{Status: []domain.IssueStatus{domain.IssueResolved}}, allPage)
	check(t, err)
	if len(resolved.Items) != 1 || resolved.Items[0].Resolution != "已退款" || resolved.Items[0].ResolvedBy == "" || resolved.Items[0].RefundID != system.ID {
		t.Fatalf("已处理：%+v", resolved.Items)
	}
	if everything, _ := s.Issues.PageIssues(ctx, domain.IssueFilter{}, allPage); len(everything.Items) != 2 {
		t.Fatalf("不限状态：%+v", everything)
	}
	again.Detail = "new"
	reopened, err := s.Issues.RecordIssue(ctx, &again)
	check(t, err)
	open, err = s.Issues.PageIssues(ctx, domain.IssueFilter{Status: []domain.IssueStatus{domain.IssueOpen}}, allPage)
	check(t, err)
	var reopenedItem *domain.Issue
	for _, item := range open.Items {
		if item.ID == first.ID {
			reopenedItem = item
		}
	}
	if !reopened || reopenedItem == nil || !strings.Contains(reopenedItem.Detail, "x\nnew") || reopenedItem.ResolvedAt != nil {
		t.Fatalf("处理后再次发生要重新打开并追加详情：%+v", open.Items)
	}
}

// ownedContract 是买断商品是否已拥有、时段的商品和发放计划的读回。
func ownedContract(t *testing.T, s Stores) {
	ctx := t.Context()
	user, forever, expired := id(), id(), id()
	tier := &domain.Segment{ID: id(), UserID: user, Type: domain.EntitlementTier, Name: "plan", Level: 3, SourceType: domain.SourceOrder,
		SourceID: id(), ProductID: id(), StartsAt: base, EndsAt: ptr(base.AddDate(0, 1, 0))}
	for _, x := range []*domain.Segment{
		{ID: id(), UserID: user, Type: domain.EntitlementFeature, Name: "tpl", Level: 1, SourceType: domain.SourceOrder, SourceID: id(), ProductID: forever, StartsAt: base},
		{ID: id(), UserID: user, Type: domain.EntitlementFeature, Name: "old", Level: 1, SourceType: domain.SourceOrder, SourceID: id(), ProductID: expired,
			StartsAt: base, EndsAt: ptr(base.Add(time.Hour))},
		tier,
	} {
		check(t, s.Entitlements.InsertSegment(ctx, x))
	}
	owned, err := s.Entitlements.OwnedProducts(ctx, user, base.Add(time.Hour))
	check(t, err)
	if len(owned) != 2 || !slices.Contains(owned, forever) || slices.Contains(owned, expired) {
		t.Fatalf("OwnedProducts 只看还有效的时段：%v", owned)
	}
	segs, err := s.Entitlements.Segments(ctx, user, domain.EntitlementTier, "plan")
	check(t, err)
	same(t, "档位时段", tier, segs[0])

	src := id()
	a := &domain.Allowance{ID: id(), UserID: user, Key: "credits", Amount: 100, Per: "P1M", SourceType: domain.SourceOrder, SourceID: src,
		AnchorAt: base, Issued: 1, NextAt: base.AddDate(0, 1, 0), EndsAt: base.AddDate(0, 2, 0)}
	check(t, s.Quota.CreateAllowance(ctx, a))
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		as, err := s.Quota.AllowancesBySource(ctx, domain.SourceOrder, src)
		if err != nil {
			return err
		}
		if len(as) != 1 {
			t.Fatalf("按来源读回发放计划：%+v", as)
		}
		same(t, "发放计划", a, as[0])
		return nil
	}))
}
