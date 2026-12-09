package domain

import (
	"context"
	"errors"
	"fmt"
	"time"
)

func (s *Service) createStoreOrder(ctx context.Context, userID string, store Store, listing *Listing, product *Product, in CreateOrderInput, now time.Time) (*Order, error) {
	if in.Quantity != 1 || in.Currency != "" || in.PaymentScene != "" || in.PromotionCode != "" {
		return nil, ErrPurchaseInvalid
	}
	subscriptions, err := s.subscriptions.SubscriptionsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, sub := range subscriptions {
		if sub.DeletedAt == nil && sub.Ownership == OwnershipPurchased && sub.AutoRenew && sub.Channel != listing.Channel &&
			(sub.Status == SubscriptionActive || sub.Status == SubscriptionGrace || sub.Status == SubscriptionOnHold) {
			return nil, ErrAlreadySubscribed
		}
	}
	o := &Order{
		ID: newID(), UserID: userID, ProductID: product.ID, ProductCode: product.Code, ListingID: listing.ID,
		Kind: OrderKindPurchase, Channel: listing.Channel, ChannelApp: listing.ChannelApp, Quantity: 1,
		Status: OrderPending, IdempotencyKey: in.IdempotencyKey, Origin: OrderOriginClient, Ownership: OwnershipPurchased,
		AmountKnown: false, ClientPlatform: in.Client.Platform, ClientVersion: in.Client.Version, ExpiresAt: now.Add(s.cfg.OrderTTL),
	}
	// PreparePurchase 以订单 UUID 为 appAccountToken，必须用最终订单 ID 再生成一次，不能另发一个 token。
	inv, err := store.PreparePurchase(o.ID, listing.ExternalRef[StoreProductRefKey])
	if err != nil {
		return nil, err
	}
	o.ClientPayload, o.ClientPayloadExpiresAt = inv.Payload, &o.ExpiresAt
	if err := s.orders.Create(ctx, o); err != nil {
		if errors.Is(err, ErrIdempotencyKeyTaken) {
			existing, getErr := s.orders.GetByIdempotencyKey(ctx, userID, in.IdempotencyKey)
			if getErr != nil {
				return nil, getErr
			}
			return s.replayStoreOrder(ctx, existing, store, in)
		}
		return nil, err
	}
	return o, nil
}

func (s *Service) replayStoreOrder(ctx context.Context, o *Order, store Store, in CreateOrderInput) (*Order, error) {
	if o.ListingID != in.ListingID || in.Quantity != 0 && in.Quantity != 1 || in.Currency != "" || in.PaymentScene != "" || in.PromotionCode != "" {
		return nil, ErrIdempotencyKeyReused
	}
	if o.Status != OrderPending {
		return o, nil
	}
	now := s.now()
	if !o.Payable(now) {
		return nil, ErrOrderExpired
	}
	if o.invocationValid(now) {
		return o, nil
	}
	listing, err := s.catalog.GetListing(ctx, o.ListingID)
	if err != nil {
		return nil, err
	}
	inv, err := store.PreparePurchase(o.ID, listing.ExternalRef[StoreProductRefKey])
	if err != nil {
		return nil, err
	}
	written, err := s.orders.SetClientPayload(ctx, o.ID, inv.Payload, o.ExpiresAt)
	if err != nil {
		return nil, err
	}
	if !written {
		cur, err := s.orders.Get(ctx, o.ID)
		if err != nil {
			return nil, err
		}
		return s.forClient(cur), nil
	}
	o.ClientPayload, o.ClientPayloadExpiresAt = inv.Payload, &o.ExpiresAt
	return o, nil
}

func (s *Service) subscriptionSource(channel string) (SubscriptionSource, error) {
	ch, ok := s.channels.enabledChannel(channel)
	if !ok {
		return nil, ErrChannelUnavailable
	}
	store, ok := ch.(SubscriptionSource)
	if !ok {
		return nil, ErrChannelUnavailable
	}
	return store, nil
}

// SubmitPurchase 验签客户端交易，在事务外取得权威状态与一页交易历史，再由唯一的 ApplyStoreState 事务入账。
func (s *Service) SubmitPurchase(ctx context.Context, userID, channel, signedTransaction string) (*Order, *Subscription, error) {
	store, err := s.subscriptionSource(channel)
	if err != nil {
		return nil, nil, err
	}
	tx, err := store.VerifyTransaction(signedTransaction)
	if err != nil || tx.Channel != channel {
		return nil, nil, ErrPurchaseInvalid
	}
	if existing, err := s.orders.OrderByChannelTxn(ctx, channel, tx.TransactionID); err == nil {
		if existing.UserID != userID {
			return nil, nil, ErrPurchaseOwnedByOther
		}
		if existing.Status == OrderPaid && existing.SubscriptionID != "" {
			sub, getErr := s.subscriptions.GetSubscription(ctx, existing.SubscriptionID)
			if getErr != nil {
				return nil, nil, getErr
			}
			if err := s.uow.Run(ctx, func(ctx context.Context) error {
				return s.publisher.EnqueueSubscriptionSync(ctx, sub.ID)
			}); err != nil {
				return nil, nil, err
			}
			return existing, sub, nil
		}
	} else if !errors.Is(err, ErrOrderNotFound) {
		return nil, nil, err
	}
	var revision string
	if existing, err := s.subscriptions.SubscriptionByChannelRef(ctx, channel, tx.ChannelApp, tx.OriginalTransactionID); err == nil {
		if existing.UserID != userID {
			return nil, nil, ErrPurchaseOwnedByOther
		}
		revision = existing.HistoryRevision
	} else if !errors.Is(err, ErrSubscriptionNotFound) {
		return nil, nil, err
	}
	current, err := store.Status(ctx, tx.OriginalTransactionID, tx.ChannelGroup)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: status", ErrStoreUnavailable)
	}
	if current.Ref != tx.OriginalTransactionID || current.ChannelApp != tx.ChannelApp || current.ChannelGroup != tx.ChannelGroup {
		return nil, nil, ErrPurchaseInvalid
	}
	history, err := store.History(ctx, tx.OriginalTransactionID, tx.ChannelGroup, revision)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: history", ErrStoreUnavailable)
	}
	if err := s.ApplyStoreState(ctx, ApplyStoreStateInput{OwnerID: userID, Current: &current, History: &history, ClaimUnclaimed: true}); err != nil {
		return nil, nil, err
	}
	sub, err := s.subscriptions.SubscriptionByChannelRef(ctx, channel, tx.ChannelApp, tx.OriginalTransactionID)
	if err != nil {
		return nil, nil, err
	}
	if err := s.decorateSubscription(ctx, sub); err != nil {
		return nil, nil, err
	}
	order, err := s.orders.OrderByChannelTxn(ctx, channel, tx.TransactionID)
	if errors.Is(err, ErrOrderNotFound) {
		order, err = s.orders.OrderByChannelTxn(ctx, channel, current.Transaction.TransactionID)
	}
	if err != nil {
		return nil, nil, err
	}
	return order, sub, nil
}

func (s *Service) decorateSubscription(ctx context.Context, v *Subscription) error {
	p, err := s.catalog.GetProduct(ctx, v.ProductID)
	if err != nil {
		return err
	}
	v.ProductCode = p.Code
	if v.PendingProductID != "" {
		pending, err := s.catalog.GetProduct(ctx, v.PendingProductID)
		if err != nil {
			return err
		}
		v.PendingProductCode = pending.Code
	}
	return nil
}

func (s *Service) Subscriptions(ctx context.Context, userID, cursor string, limit int) ([]*Subscription, string, error) {
	items, next, err := s.subscriptions.PageSubscriptionsByUser(ctx, userID, cursor, normalizeLimit(limit))
	if err != nil {
		return nil, "", err
	}
	for _, v := range items {
		if err := s.decorateSubscription(ctx, v); err != nil {
			return nil, "", err
		}
	}
	return items, next, nil
}

func (s *Service) Subscription(ctx context.Context, userID, id string) (*Subscription, error) {
	v, err := s.subscriptions.GetSubscription(ctx, id)
	if err != nil {
		return nil, err
	}
	if v.UserID != userID {
		return nil, ErrSubscriptionNotFound
	}
	if err := s.decorateSubscription(ctx, v); err != nil {
		return nil, err
	}
	return v, nil
}

func (s *Service) SubscriptionManageURL(v *Subscription) string {
	ch, ok := s.channels.get(v.Channel)
	if !ok {
		return ""
	}
	store, ok := ch.(Store)
	if !ok {
		return ""
	}
	return store.ManageURL()
}
