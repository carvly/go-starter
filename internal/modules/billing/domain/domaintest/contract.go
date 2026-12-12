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
	Orders        domain.OrderRepository
	Refunds       domain.RefundRepository
	Issues        domain.IssueRepository
	Awards        domain.AwardRepository
	Trials        domain.TrialRepository
	Redeem        domain.RedeemRepository
	Promotions    domain.PromotionRepository
	Notifications domain.ChannelNotificationRepository
	Subscriptions domain.SubscriptionRepository
	Memberships   domain.MembershipRepository
	UserData      domain.UserDataStore
	// UoW 包住需要事务的调用（行锁、advisory lock）。
	UoW uow.UnitOfWork
}

// StoresFrom 从 domain.Deps 取出全部 Repository 和工作单元：内存实现（Store.Deps）和 Postgres 实现（postgres.Deps）都由它
// 转成 Stores，新增 Repository 时只改 Deps 的构造和这里。
func StoresFrom(d domain.Deps) Stores {
	return Stores{
		Catalog: d.Catalog, Orders: d.Orders, Refunds: d.Refunds, Issues: d.Issues, Awards: d.Awards, Trials: d.Trials, Redeem: d.Redeem, Promotions: d.Promotions,
		Notifications: d.Notifications, Subscriptions: d.Subscriptions,
		Memberships: d.Memberships, UserData: d.UserData, UoW: d.UoW,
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
	t.Run("订单", func(t *testing.T) { orderContract(t, newStores(t)) })
	t.Run("关单", func(t *testing.T) { closeContract(t, newStores(t)) })
	t.Run("边界语义", func(t *testing.T) { edgeContract(t, newStores(t)) })
	t.Run("确认发货", func(t *testing.T) { deliveryContract(t, newStores(t)) })
	t.Run("渠道通知收件箱", func(t *testing.T) { channelNotificationContract(t, newStores(t)) })
	t.Run("商店订阅与交易存储", func(t *testing.T) { subscriptionContract(t, newStores(t)); storeRepositoryContract(t, newStores(t)) })
	t.Run("会员时长、时段、快照与变动记录", func(t *testing.T) { membershipContract(t, newStores(t)) })
	t.Run("用户数据", func(t *testing.T) { userDataContract(t, newStores(t)) })
	t.Run("后台只读", func(t *testing.T) { adminReadContract(t, newStores(t)) })
	t.Run("退款与待处理", func(t *testing.T) { refundContract(t, newStores(t)) })
	t.Run("授予", func(t *testing.T) { awardContract(t, newStores(t)) })
	t.Run("兑换码", func(t *testing.T) { redeemContract(t, newStores(t)) })
	t.Run("优惠", func(t *testing.T) { promotionContract(t, newStores(t)) })
	t.Run("免费试用", func(t *testing.T) { trialContract(t, newStores(t)) })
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
	if err := s.Memberships.SaveState(ctx, &domain.MembershipState{UserID: user, Level: 1, Version: 1}); err == nil {
		t.Error("SaveState 对不存在的快照应当报错")
	}

	// SetClientPayload：订单不存在返回 ErrOrderNotFound。
	_, missingErr := s.Orders.SetInvocation(ctx, id(), domain.Invocation{Payload: map[string]any{"a": 1}, ExpiresAt: base}, base)
	wantErr(t, missingErr, domain.ErrOrderNotFound)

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
