package domain

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
)

// maxQuantity 是一单最多几件：Google、华为的消耗型商品一次最多 10 件，我方定价的渠道放宽到 100。
const maxQuantity = 100

// CreateOrderInput 是下单参数。
type CreateOrderInput struct {
	ListingID string
	// Quantity 为 0 时按 1。
	Quantity int64
	// Currency 为空时取上架项唯一的币种。
	Currency       string
	IdempotencyKey string
	Client         ClientContext
	// PaymentScene 是客户端声明的支付场景，为空时渠道按端选默认的；解析后存在订单上，参与幂等比较。
	PaymentScene string
	// ClientIP 是用户终端的 IP，只在预下单时使用。
	ClientIP string
	// PromotionCode 是用户输入的优惠码；为空时用自动适用的优惠。
	PromotionCode string
	// PayerCredential 是客户端随下单提交的一次性付款人凭据（见 PaymentRequest.PayerCredential），只在预下单时使用，不参与
	// 幂等比较。
	PayerCredential string
}

// CreateOrder 下单：校验上架项对这个客户端可见、渠道已启用、购买资格和支付场景，按上架项价格和优惠算金额（只来自服务端），
// 建 pending 订单（用了优惠时在同一个事务里预占），再在事务外向渠道预下单。按 (用户, Idempotency-Key) 幂等：参数（含解析后的支付场景）相同时返回已建的
// 订单，不同返回 ErrIdempotencyKeyReused；预下单失败时订单保持 pending，用同一个 Key 重试即可。
func (s *Service) CreateOrder(ctx context.Context, userID string, in CreateOrderInput) (*Order, error) {
	if in.Quantity == 0 {
		in.Quantity = 1
	}
	in.Currency = strings.ToUpper(strings.TrimSpace(in.Currency))
	if existing, err := s.orders.GetByIdempotencyKey(ctx, userID, in.IdempotencyKey); err == nil {
		return s.replay(ctx, existing, in)
	} else if !errors.Is(err, ErrOrderNotFound) {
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
	held, err := s.holdings(ctx, userID)
	if err != nil {
		return nil, err
	}
	offer, err := s.offer(ctx, userID, listing, product, in.Client, held, now)
	if err != nil {
		return nil, err
	}
	if offer.Unavailable != nil {
		return nil, offer.Unavailable
	}
	if in.Quantity < 1 || in.Quantity > maxQuantity || product.Kind == ProductNonConsumable && in.Quantity != 1 {
		return nil, ErrQuantityInvalid
	}
	if offer.Ineligible != nil {
		return nil, offer.Ineligible
	}
	if offer.Store != nil {
		return s.createStoreOrder(ctx, userID, offer.Store, listing, product, in, now)
	}
	price, ok := listing.Price(in.Currency)
	if !ok {
		return nil, ErrCurrencyUnavailable
	}
	listAmount, ok := multiply(price.AmountCents, in.Quantity)
	if !ok {
		return nil, ErrQuantityInvalid
	}
	kind, amount := OrderKindPurchase, listAmount
	code := normalizePromotionCode(in.PromotionCode)
	promo := offer.Promotion[price.Currency]
	if code != "" {
		if promo, err = s.codePromotion(ctx, userID, code, product, price, in.Client, held, now); err != nil {
			return nil, err
		}
	}
	var discount int64
	if promo != nil {
		discount = promo.UnitOff * in.Quantity
		amount -= discount
	}
	scene, app, err := offer.Checkout.ResolveScene(in.Client, in.PaymentScene)
	if err != nil {
		return nil, err
	}
	if f, ok := offer.Checkout.(AmountFloor); ok && amount/in.Quantity < f.MinUnitAmountCents(scene, price.Currency) {
		return nil, ErrPaymentAmountTooLow
	}
	o := &Order{
		ID: newID(), UserID: userID, ProductID: product.ID, ProductCode: product.Code, ListingID: listing.ID, Kind: kind,
		Channel: listing.Channel, ChannelApp: cmp.Or(app, listing.ChannelApp), Quantity: in.Quantity,
		ListAmountCents: listAmount, AmountCents: amount, DiscountCents: discount, PromotionCode: code, Currency: price.Currency,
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

// replay 处理重复的 Idempotency-Key：参数相同时返回已建的订单。订单还能支付而调起参数没有或已过期时，用订单上存的场景
// 重新预下单；pending 订单已过期时返回 ErrOrderExpired，客户端换一个 Key 重新下单。
func (s *Service) replay(ctx context.Context, o *Order, in CreateOrderInput) (*Order, error) {
	if o.ListingID != in.ListingID || o.Quantity != in.Quantity || in.Currency != "" && o.Currency != in.Currency ||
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
		scene, _, err := checkout.ResolveScene(in.Client, in.PaymentScene)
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

// ConfirmPayment 入账：渠道确认支付成功（通知或查单的结果）后，在一个事务里把订单改为 paid 并按商品发放权益。重复确认
// 同一笔交易什么也不做。订单已被另一笔交易支付过时返回 ErrPaidByAnotherTransaction（重复支付，要退款）；渠道、金额或币种
// 与订单不一致时不入账，返回 ErrPaymentMismatch（告警人工处理）；关单后才确认的照常入账（已收到的钱一定履约）。
func (s *Service) ConfirmPayment(ctx context.Context, channel, orderID string, r PaymentResult) error {
	owner, err := s.orders.Get(ctx, orderID)
	if err != nil {
		return err
	}
	return s.uow.Run(ctx, func(ctx context.Context) error {
		// 锁的顺序统一是先用户、再订单（见 applyRefund）：退款收回在用户锁里会锁还没付款的升级订单。
		if err := s.entitlements.LockUser(ctx, owner.UserID); err != nil {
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
		reason, err := s.ineligibility(ctx, o, p)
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
		if err := s.fulfill(ctx, o.source(), p); err != nil || o.PromotionID == "" {
			return err
		}
		return s.redeemPromotion(ctx, o)
	})
}

// ineligibility 是入账时不能发放的原因，能发放时为空串。下单之后、付款之前情况可能已经变了，入账前重新校验：不满足时钱已经
// 收了，不能拒绝入账，改为不发放（undeliverable）。
//   - 档位商品：当前有效档位已经比它高（如先下了一笔 Pro 不付，买了 Max 再回来付 Pro），发了也会被盖住；
//   - 买断商品：已经拥有（两笔订单都付了）。
//
// 必须在用户锁里调用，与发放在同一个锁里：同一用户的两笔订单并发入账时，后一笔要看到前一笔发放的结果再校验，否则两笔都会
// 通过。
func (s *Service) ineligibility(ctx context.Context, o *Order, p *Product) (string, error) {
	var err error
	reason := ""
	switch {
	case p.Kind.timed():
		group, level, _ := p.Tier()
		var cur int
		if cur, err = s.TierLevel(ctx, o.UserID, group); cur > level {
			reason = fmt.Sprintf("current level %d in %s is above the purchased level %d", cur, group, level)
		}
	case p.Kind == ProductNonConsumable:
		var owned []string
		if owned, err = s.entitlements.OwnedProducts(ctx, o.UserID, s.now()); slices.Contains(owned, p.ID) {
			reason = "product already owned"
		}
	}
	return reason, err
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
