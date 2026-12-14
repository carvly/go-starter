package domain

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"app.local/internal/modules/billing/events"
)

// maxQuantity 是一单最多几件会员卡。
const maxQuantity = 100

// CreateOrderInput 是下单参数。
type CreateOrderInput struct {
	ListingID string
	// Quantity 为 0 时按 1。
	Quantity       int64
	IdempotencyKey string
	// Client 是客户端自报的信息：支付场景由它推出的支付环境决定（PaymentEnvOf、Checkout.ResolveScene），存在订单上，参与
	// 幂等比较。
	Client ClientContext
	// ClientIP 是用户终端的 IP，只在预下单时使用。
	ClientIP string
	// PromotionCode 是用户输入的优惠码；为空时用自动适用的优惠。
	PromotionCode string
	// PayerCredential 是客户端随下单提交的一次性付款人凭据（见 PaymentRequest.PayerCredential），只在预下单时使用，不参与
	// 幂等比较。
	PayerCredential string
}

// CreateOrder 下单：校验上架项对这个客户端可见、渠道已启用、购买资格和支付场景（由客户端的支付环境推出），按上架项价格和
// 优惠算金额（只来自服务端），建 pending 订单（用了优惠时在同一个事务里预占），再在事务外向渠道预下单。按 (用户,
// Idempotency-Key) 幂等：参数（含推出的支付场景）相同时返回已建的订单，不同返回 ErrIdempotencyKeyReused；预下单失败时
// 订单保持 pending，用同一个 Key 重试即可。
func (s *Service) CreateOrder(ctx context.Context, userID string, in CreateOrderInput) (*Order, error) {
	if in.Quantity == 0 {
		in.Quantity = 1
	}
	if existing, err := s.orders.GetByIdempotencyKey(ctx, userID, in.IdempotencyKey); err == nil {
		return s.replay(ctx, existing, in)
	} else if !errors.Is(err, ErrOrderNotFound) {
		return nil, err
	}

	env, err := PaymentEnvOf(in.Client)
	if err != nil {
		return nil, err
	}
	now := s.now()
	listing, err := s.catalog.GetListing(ctx, in.ListingID)
	if errors.Is(err, ErrListingNotFound) {
		return nil, ErrListingUnavailable
	}
	if err != nil {
		return nil, err
	}
	product, err := s.catalog.GetProduct(ctx, listing.ProductID)
	if err != nil {
		return nil, err
	}
	held, err := s.holdings(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	offer, err := s.offer(ctx, userID, listing, product, in.Client, env, held, now)
	if err != nil {
		return nil, err
	}
	if offer.Unavailable != nil {
		return nil, offer.Unavailable
	}
	if in.Quantity < 1 || in.Quantity > maxQuantity {
		return nil, ErrQuantityInvalid
	}
	if offer.Ineligible != nil {
		return nil, offer.Ineligible
	}
	if offer.Store != nil {
		return s.createStoreOrder(ctx, userID, offer.Store, listing, product, in, now)
	}
	listAmount, ok := multiply(listing.AmountCents, in.Quantity)
	if !ok {
		return nil, ErrQuantityInvalid
	}
	kind, amount := OrderKindPurchase, listAmount
	code := normalizePromotionCode(in.PromotionCode)
	promo := offer.Promotion
	if code != "" {
		if promo, err = s.codePromotion(ctx, userID, code, product, listing.AmountCents, in.Client, held, now); err != nil {
			return nil, err
		}
	}
	var discount int64
	if promo != nil {
		discount = promo.UnitOff * in.Quantity
		amount -= discount
	}
	scene, app := offer.Scene, offer.App
	if f, ok := offer.Checkout.(AmountFloor); ok && amount/in.Quantity < f.MinUnitAmountCents(scene, s.cfg.Currency) {
		return nil, ErrPaymentAmountTooLow
	}
	o := &Order{
		ID: newID(), UserID: userID, ProductID: product.ID, ProductCode: product.Code, ListingID: listing.ID, Kind: kind,
		Channel: listing.Channel, ChannelApp: cmp.Or(app, listing.ChannelApp), Quantity: in.Quantity,
		ListAmountCents: listAmount, AmountCents: amount, DiscountCents: discount, PromotionCode: code, Currency: s.cfg.Currency,
		Status: OrderPending, PaymentScene: scene, IdempotencyKey: in.IdempotencyKey,
		Origin: OrderOriginClient, Ownership: OwnershipPurchased, AmountKnown: true,
		ClientPlatform: in.Client.Platform, ClientVersion: in.Client.Version,
		ExpiresAt: now.Add(s.cfg.OrderTTL),
	}
	if promo != nil {
		o.PromotionID = promo.Promotion.ID
	}
	err = s.uow.Run(ctx, func(ctx context.Context) error {
		if err := s.orders.Create(ctx, o); err != nil {
			return err
		}
		if promo == nil {
			return nil
		}
		return s.promotions.ReservePromotion(ctx, &Redemption{
			OrderID: o.ID, PromotionID: promo.Promotion.ID, UserID: userID, OncePerUser: promo.Promotion.OncePerUser,
			Status: RedemptionReserved,
		}, promo.Promotion.TotalLimit)
	})
	if err != nil {
		if errors.Is(err, ErrIdempotencyKeyTaken) {
			existing, err := s.orders.GetByIdempotencyKey(ctx, userID, in.IdempotencyKey)
			if err != nil {
				return nil, err
			}
			return s.replay(ctx, existing, in)
		}
		return nil, err
	}
	return s.requestPayment(ctx, o, offer.Checkout, paymentRequest(o, listing, product, in))
}

// replay 处理重复的 Idempotency-Key：参数相同（含这次推出的支付场景）时返回已建的订单。订单还能支付而调起参数没有或已
// 过期时，用订单上存的场景重新预下单；pending 订单已过期时返回 ErrOrderExpired，客户端换一个 Key 重新下单。
func (s *Service) replay(ctx context.Context, o *Order, in CreateOrderInput) (*Order, error) {
	if o.ListingID != in.ListingID || o.Quantity != in.Quantity ||
		normalizePromotionCode(in.PromotionCode) != o.PromotionCode {
		return nil, ErrIdempotencyKeyReused
	}
	if ch, ok := s.channels.enabledChannel(o.Channel); ok {
		if store, isStore := ch.(Store); isStore {
			return s.replayStoreOrder(ctx, o, store, in)
		}
	}
	checkout, err := s.orderCheckout(o)
	if err != nil {
		return nil, err
	}
	var sceneErr error
	if checkout != nil {
		env, err := PaymentEnvOf(in.Client)
		scene := ""
		if err == nil {
			scene, _, err = checkout.ResolveScene(env)
		}
		if err == nil && scene != o.PaymentScene {
			return nil, ErrIdempotencyKeyReused
		}
		sceneErr = err
	}
	// 已支付或已关闭的订单没有东西要付，不因场景配置的变化报错。
	if o.Status != OrderPending {
		return o, nil
	}
	if sceneErr != nil {
		return nil, sceneErr
	}
	now := s.now()
	if !o.Payable(now) {
		return nil, ErrOrderExpired
	}
	if o.invocationValid(now) {
		return o, nil
	}
	if checkout == nil {
		return nil, ErrChannelUnavailable
	}
	product, err := s.catalog.GetProduct(ctx, o.ProductID)
	if err != nil {
		return nil, err
	}
	listing, err := s.catalog.GetListing(ctx, o.ListingID)
	if err != nil {
		return nil, err
	}
	return s.requestPayment(ctx, o, checkout, paymentRequest(o, listing, product, in))
}

// paymentRequest 是订单的预下单参数，第一次下单和重新预下单都由它构造：金额、件数、商品标识只来自订单和上架项。
func paymentRequest(o *Order, l *Listing, p *Product, in CreateOrderInput) PaymentRequest {
	return PaymentRequest{
		OrderID: o.ID, UserID: o.UserID, PayerCredential: in.PayerCredential, OrderNumber: o.Number(), ChannelApp: o.ChannelApp,
		Title: p.Title, ExternalRef: l.ExternalRef, Quantity: o.Quantity, ListAmountCents: o.ListAmountCents,
		AmountCents: o.AmountCents, Currency: o.Currency, ExpiresAt: o.ExpiresAt, Client: in.Client,
		Scene: o.PaymentScene, ClientIP: in.ClientIP,
	}
}

// requestPayment 在事务外向渠道预下单，保存给客户端的参数和有效期，以及渠道核对过的付款人和环境。请求本身不合适的错误原样
// 返回；渠道不再接受这个订单时返回 ErrOrderExpired（客户端换一个 Idempotency-Key 重新下单）；其它错误按渠道暂时不可用处理。
func (s *Service) requestPayment(ctx context.Context, o *Order, ch Checkout, req PaymentRequest) (*Order, error) {
	inv, err := ch.CreatePayment(ctx, req)
	switch {
	case errors.Is(err, ErrPayerIdentityRequired):
		return nil, err
	case errors.Is(err, ErrPaymentWindowClosed):
		s.log().WarnContext(ctx, "billing: channel no longer accepts the order", slog.String("order_id", o.ID), slog.String("channel", o.Channel), slog.Any("error", err))
		return nil, ErrOrderExpired
	case err != nil:
		s.log().WarnContext(ctx, "billing: create payment failed", slog.String("order_id", o.ID), slog.String("channel", o.Channel), slog.Any("error", err))
		return nil, ErrPaymentFailed
	}
	return s.saveInvocation(ctx, o, *inv)
}

// 交给客户端的调起参数至少还要能用 minInvocationWindow。保存参数时写入的那一刻（不是调用前）才算数：写入限定在
// invocationWriteTimeout 内完成（超时由数据库驱动取消语句），所以要求订单和参数的有效期都晚于"开始保存的时刻 +
// invocationWriteTimeout + minInvocationWindow"，就保证了真正写入时两者都还剩至少 minInvocationWindow。用的是与关单扫描
// 相同的应用时钟，不和数据库时钟混用；写入后到客户端收到的耗时远小于这个窗口。
const (
	minInvocationWindow    = time.Minute
	invocationWriteTimeout = 5 * time.Second
)

// saveInvocation 保存预下单的结果（有效期截到订单的有效期）并返回给客户端看的订单，我方发起的支付和商店订单共用。没写入时
// 不交出这份参数：订单已被取消、关单或入账的返回它现在的样子（已关闭的订单可能已经释放了优惠）；订单剩下的有效期不够的返回
// ErrOrderExpired（客户端换一个 Idempotency-Key 重新下单）；订单还够、是渠道给的参数太快过期的按渠道暂时不可用返回
// ErrPaymentFailed（同一个 Key 重试）。
func (s *Service) saveInvocation(ctx context.Context, o *Order, inv Invocation) (*Order, error) {
	if o.ExpiresAt.Before(inv.ExpiresAt) {
		inv.ExpiresAt = o.ExpiresAt
	}
	usableAfter := s.now().Add(invocationWriteTimeout + minInvocationWindow)
	writeCtx, cancel := context.WithTimeout(ctx, invocationWriteTimeout)
	written, err := s.orders.SetInvocation(writeCtx, o.ID, inv, usableAfter)
	cancel()
	if err != nil {
		return nil, err
	}
	if written {
		o.ClientPayload, o.ClientPayloadExpiresAt, o.Payer, o.Sandbox = inv.Payload, &inv.ExpiresAt, inv.Payer, inv.Sandbox
		return o, nil
	}
	cur, err := s.orders.Get(ctx, o.ID)
	if err != nil {
		return nil, err
	}
	switch {
	case cur.Status != OrderPending:
		return s.forClient(cur), nil
	case !cur.ExpiresAt.After(usableAfter):
		return nil, ErrOrderExpired
	}
	s.log().WarnContext(ctx, "billing: channel returned an invocation that expires too soon", slog.String("order_id", o.ID),
		slog.String("channel", o.Channel), slog.Time("expires_at", inv.ExpiresAt))
	return nil, ErrPaymentFailed
}

// ConfirmPayment 入账：渠道确认支付成功（通知或查单的结果）后，在一个事务里把订单改为 paid 并放进会员时长。重复确认
// 同一笔交易什么也不做。订单已被另一笔交易支付过时返回 ErrPaidByAnotherTransaction（重复支付，要退款）；渠道、金额或币种
// 与订单不一致时不入账，返回 ErrPaymentMismatch（告警人工处理）；关单后才确认的照常入账（已收到的钱一定履约）。
func (s *Service) ConfirmPayment(ctx context.Context, channel, orderID string, r PaymentResult) error {
	owner, err := s.orders.Get(ctx, orderID)
	if err != nil {
		return err
	}
	return s.uow.Run(ctx, func(ctx context.Context) error {
		// 锁的顺序统一是先用户、再订单（见 applyRefund），与退款收回一致，不会互相等待。
		if err := s.memberships.LockUser(ctx, owner.UserID); err != nil {
			return err
		}
		o, err := s.orders.Lock(ctx, orderID)
		if err != nil {
			return err
		}
		if o.Channel != channel {
			return fmt.Errorf("%w: order %s belongs to channel %s, confirmed by %s", ErrPaymentMismatch, o.ID, o.Channel, channel)
		}
		if r.ChannelApp != "" && r.ChannelApp != o.ChannelApp {
			return fmt.Errorf("%w: order %s was placed with app %q, confirmed by %q", ErrPaymentMismatch, o.ID, o.ChannelApp, r.ChannelApp)
		}
		if o.Status == OrderPaid {
			if o.ChannelTxnID == r.ChannelTxnID {
				return nil
			}
			return fmt.Errorf("%w: order %s already paid by transaction %s, got %s", ErrPaidByAnotherTransaction, o.ID, o.ChannelTxnID, r.ChannelTxnID)
		}
		if r.AmountCents != o.AmountCents || r.Currency != o.Currency {
			return fmt.Errorf("%w: order %s expects %d %s, channel reports %d %s", ErrPaymentMismatch, o.ID, o.AmountCents, o.Currency, r.AmountCents, r.Currency)
		}
		if o.Status == OrderClosed {
			s.log().WarnContext(ctx, "billing: payment confirmed after the order was closed", slog.String("order_id", o.ID))
		}
		p, err := s.catalog.GetProduct(ctx, o.ProductID)
		if err != nil {
			return err
		}
		now := s.now()
		reason, err := s.ineligibility(ctx, o, p, now)
		if err != nil {
			return err
		}
		f := FulfillmentDelivered
		if reason != "" {
			f = FulfillmentUndeliverable
		}
		if err := s.orders.MarkPaid(ctx, o.ID, r.ChannelTxnID, r.PaidAt, f); err != nil {
			return err
		}
		o.Status, o.Fulfillment = OrderPaid, f
		if reason != "" {
			return s.undeliverable(ctx, o, reason)
		}
		term := &Term{UserID: o.UserID, Level: p.Level, SourceType: SourceOrder, SourceID: o.ID, Duration: p.Duration, Count: o.Quantity}
		if err := s.addTerm(ctx, term, now, cause{Cause: CauseOrder, CauseID: o.ID, Reason: events.ReasonPurchase}); err != nil || o.PromotionID == "" {
			return err
		}
		return s.redeemPromotion(ctx, o)
	})
}

// ineligibility 是入账时不能发放的原因，能发放时为空串。下单之后、付款之前情况可能已经变了（如付款前订阅出现、先下了一笔
// 低级别的卡不付，买了高级别再回来付），入账前在用户锁里用同一个判断函数重查：不满足时钱已经收了，不能拒绝入账，改为不发放
// （undeliverable）。必须与发放在同一个用户锁里：同一用户的两笔订单并发入账时，后一笔要看到前一笔发放的结果再判断。
func (s *Service) ineligibility(ctx context.Context, o *Order, p *Product, now time.Time) (string, error) {
	st, err := s.standing(ctx, o.UserID, now)
	if err != nil {
		return "", err
	}
	if err := st.allowCard(p.Level); err != nil {
		return err.Error(), nil
	}
	return "", nil
}

// undeliverable 处理入账时不能发放的订单：记一条待处理、释放优惠，由系统发起全额退款（渠道不能退款时记待处理）。
func (s *Service) undeliverable(ctx context.Context, o *Order, reason string) error {
	kind := IssueIneligiblePayment
	if err := s.recordIssue(ctx, &Issue{
		Kind: kind, DedupeKey: string(kind) + ":" + o.ID, UserID: o.UserID, OrderID: o.ID,
		Detail: "paid but not delivered, refunding in full: " + reason,
	}); err != nil {
		return err
	}
	if o.PromotionID != "" {
		if err := s.promotions.ReleaseRedemption(ctx, o.ID); err != nil {
			return err
		}
	}
	return s.startSystemRefund(ctx, o, o.AmountCents, "undeliverable", "订单已不满足购买资格，全额退款")
}

// orderSyncAfter 是客户端查询时订单还 pending 多久后触发一次查单：支付完成后通知通常几秒内到达，超过这个时间按通知可能丢失处理。
const orderSyncAfter = 10 * time.Second

// Order 是用户自己的一笔订单；不是本人的按不存在处理。订单 pending 超过 orderSyncAfter 时入队一次查单，客户端轮询时
// 不必等通知或关单扫描。
func (s *Service) Order(ctx context.Context, userID, id string) (*Order, error) {
	o, err := s.orders.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if o.UserID != userID {
		return nil, ErrOrderNotFound
	}
	if o.Status == OrderPending && o.ClientPayload != nil && s.now().Sub(o.CreatedAt) >= orderSyncAfter {
		checkout, err := s.orderCheckout(o)
		if err != nil {
			return nil, err
		}
		if checkout != nil {
			if err := s.uow.Run(ctx, func(ctx context.Context) error { return s.publisher.EnqueueOrderSync(ctx, o.ID) }); err != nil {
				s.log().WarnContext(ctx, "billing: enqueue order sync failed", slog.String("order_id", o.ID), slog.Any("error", err))
			}
		}
	}
	return s.forClient(o), nil
}

// forClient 是给客户端看的订单：调起参数已过期时不返回（打不开的链接没有用），用同一个 Idempotency-Key 重新下单获取新的。
func (s *Service) forClient(o *Order) *Order {
	if o.ClientPayload != nil && !o.invocationValid(s.now()) {
		c := *o
		c.ClientPayload = nil
		return &c
	}
	return o
}

// Orders 是用户的订单，cursor 分页。
func (s *Service) Orders(ctx context.Context, userID, cursor string, limit int) ([]*Order, string, error) {
	items, next, err := s.orders.PageByUser(ctx, userID, cursor, normalizeLimit(limit))
	for i, o := range items {
		items[i] = s.forClient(o)
	}
	return items, next, err
}
