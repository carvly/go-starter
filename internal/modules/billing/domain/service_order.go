package domain

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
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
}

// CreateOrder 下单：校验上架项对这个客户端可见、渠道已启用、购买资格和支付场景，按上架项价格算金额（只来自服务端），
// 建 pending 订单，再在事务外向渠道预下单。按 (用户, Idempotency-Key) 幂等：参数（含解析后的支付场景）相同时返回已建的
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
	price, ok := listing.Price(in.Currency)
	if !ok {
		return nil, ErrCurrencyUnavailable
	}
	amount, ok := multiply(price.AmountCents, in.Quantity)
	if !ok {
		return nil, ErrQuantityInvalid
	}
	scene, app, err := offer.Checkout.ResolveScene(in.Client, in.PaymentScene)
	if err != nil {
		return nil, err
	}
	o := &Order{
		ID: newID(), UserID: userID, ProductID: product.ID, ProductCode: product.Code, ListingID: listing.ID,
		Channel: listing.Channel, ChannelApp: cmp.Or(app, listing.ChannelApp), Quantity: in.Quantity,
		ListAmountCents: amount, AmountCents: amount, Currency: price.Currency,
		Status: OrderPending, PaymentScene: scene, IdempotencyKey: in.IdempotencyKey,
		ClientPlatform: in.Client.Platform, ClientVersion: in.Client.Version,
		ExpiresAt: now.Add(s.cfg.OrderTTL),
	}
	if err := s.orders.Create(ctx, o); err != nil {
		if errors.Is(err, ErrIdempotencyKeyTaken) {
			existing, err := s.orders.GetByIdempotencyKey(ctx, userID, in.IdempotencyKey)
			if err != nil {
				return nil, err
			}
			return s.replay(ctx, existing, in)
		}
		return nil, err
	}
	return s.requestPayment(ctx, o, offer.Checkout, product, in)
}

// replay 处理重复的 Idempotency-Key：参数相同时返回已建的订单。订单还能支付而调起参数没有或已过期时，用订单上存的场景
// 重新预下单；pending 订单已过期时返回 ErrOrderExpired，客户端换一个 Key 重新下单。
func (s *Service) replay(ctx context.Context, o *Order, in CreateOrderInput) (*Order, error) {
	if o.ListingID != in.ListingID || o.Quantity != in.Quantity || in.Currency != "" && o.Currency != in.Currency {
		return nil, ErrIdempotencyKeyReused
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
	return s.requestPayment(ctx, o, checkout, product, in)
}

// requestPayment 在事务外向渠道预下单，保存给客户端的参数和有效期。请求本身不合适的错误原样返回；渠道不再接受这个订单时
// 返回 ErrOrderExpired（客户端换一个 Idempotency-Key 重新下单）；其它错误按渠道暂时不可用处理。
func (s *Service) requestPayment(ctx context.Context, o *Order, ch Checkout, p *Product, in CreateOrderInput) (*Order, error) {
	inv, err := ch.CreatePayment(ctx, PaymentRequest{
		OrderID: o.ID, UserID: o.UserID, OrderNumber: o.Number(), ChannelApp: o.ChannelApp, Title: p.Title,
		AmountCents: o.AmountCents, Currency: o.Currency, ExpiresAt: o.ExpiresAt, Client: in.Client,
		Scene: o.PaymentScene, ClientIP: in.ClientIP,
	})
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
	expiresAt := inv.ExpiresAt
	if o.ExpiresAt.Before(expiresAt) {
		expiresAt = o.ExpiresAt
	}
	if err := s.orders.SetClientPayload(ctx, o.ID, inv.Payload, expiresAt); err != nil {
		return nil, err
	}
	o.ClientPayload, o.ClientPayloadExpiresAt = inv.Payload, &expiresAt
	return o, nil
}

// ConfirmPayment 入账：渠道确认支付成功（通知或查单的结果）后，在一个事务里把订单改为 paid 并按商品发放权益。重复确认
// 同一笔交易什么也不做。订单已被另一笔交易支付过时返回 ErrPaidByAnotherTransaction（重复支付，要退款）；渠道、金额或币种
// 与订单不一致时不入账，返回 ErrPaymentMismatch（告警人工处理）；关单后才确认的照常入账（已收到的钱一定履约）。
func (s *Service) ConfirmPayment(ctx context.Context, channel, orderID string, r PaymentResult) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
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
		if err := s.orders.MarkPaid(ctx, o.ID, r.ChannelTxnID, r.PaidAt); err != nil {
			return err
		}
		p, err := s.catalog.GetProduct(ctx, o.ProductID)
		if err != nil {
			return err
		}
		return s.fulfill(ctx, o.source(), p)
	})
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
		if err := s.uow.Run(ctx, func(ctx context.Context) error { return s.publisher.EnqueueOrderSync(ctx, o.ID) }); err != nil {
			s.log().WarnContext(ctx, "billing: enqueue order sync failed", slog.String("order_id", o.ID), slog.Any("error", err))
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
