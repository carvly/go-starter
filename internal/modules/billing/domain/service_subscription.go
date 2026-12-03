package domain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"app.local/internal/modules/billing/events"
)

// ApplyStoreState 是商店订阅唯一对齐事务：所有 Apple IO 已由调用方在事务外完成。
func (s *Service) ApplyStoreState(ctx context.Context, in ApplyStoreStateInput) (err error) {
	started := time.Now()
	channel := ""
	sandbox := false
	if in.Current != nil {
		channel, sandbox = in.Current.Transaction.Channel, in.Current.Transaction.Sandbox
	}
	defer func() {
		if s.metrics != nil {
			status := "success"
			if err != nil {
				status = "error"
			}
			s.metrics.ObserveSubscriptionSync(ctx, channel, status, subscriptionSyncErrorType(err), sandbox, time.Since(started))
		}
	}()
	if in.OwnerID == "" || in.Current == nil {
		return ErrPurchaseInvalid
	}
	current := in.Current
	if current.Ref == "" || current.Transaction.OriginalTransactionID != current.Ref || !current.Status.Valid() {
		return ErrPurchaseInvalid
	}
	return s.uow.Run(ctx, func(ctx context.Context) error {
		if err := s.entitlements.LockUser(ctx, in.OwnerID); err != nil {
			return err
		}
		store, err := s.subscriptionSource(current.Transaction.Channel)
		if err != nil {
			return err
		}
		sub, err := s.subscriptions.LockSubscriptionByChannelRef(ctx, current.Transaction.Channel, current.ChannelApp, current.Ref)
		if err != nil && !errors.Is(err, ErrSubscriptionNotFound) {
			return err
		}
		if err == nil && sub.UserID != in.OwnerID {
			return ErrPurchaseOwnedByOther
		}
		isNew := errors.Is(err, ErrSubscriptionNotFound)
		if isNew {
			if err := s.verifyStoreOwnership(ctx, &Subscription{UserID: in.OwnerID}, current.Transaction, true); err != nil {
				return err
			}
			mapped, _, product, mapErr := s.mapStoreProduct(ctx, store, current.Transaction)
			if mapErr != nil {
				return mapErr
			}
			if !mapped {
				if err := s.recordStoreProductIssue(ctx, &Subscription{UserID: in.OwnerID}, current.Transaction); err != nil {
					return err
				}
				return ErrPurchaseProductUnmapped
			}
			newSubscription := domainSubscriptionFor(current, product, in.OwnerID)
			if s.users != nil {
				live, err := s.users.LiveUsers(ctx, []string{in.OwnerID})
				if err != nil {
					return err
				}
				if !live[in.OwnerID] {
					now := s.now()
					newSubscription.DeletedAt = &now
				}
			}
			sub = &newSubscription
			if err := s.subscriptions.CreateSubscription(ctx, sub); err != nil {
				if errors.Is(err, ErrSubscriptionTaken) {
					return ErrPurchaseOwnedByOther
				}
				return err
			}
		}
		before := *sub
		if isNew {
			before = Subscription{}
		}
		var projectionEvent *StoreEvent
		latestCurrentEventObserved := time.Time{}
		latestCurrentEventKind := ""
		noteEvent := func(event *StoreEvent) {
			if !event.changesAccess() || event.Transaction.TransactionID != current.Transaction.TransactionID {
				return
			}
			if event.Kind == "REFUND_REVERSED" {
				projectionEvent = event
			}
			if !event.ObservedAt.Before(latestCurrentEventObserved) {
				latestCurrentEventObserved = event.ObservedAt
				latestCurrentEventKind = event.Kind
			}
		}
		if !isNew {
			if err := s.verifyStoreOwnership(ctx, sub, current.Transaction, false); err != nil {
				return err
			}
		}
		if !current.ObservedAt.Before(sub.ObservedAt) || isNew {
			if err := s.applyCurrentSubscription(ctx, store, sub, *current, false); err != nil {
				if !errors.Is(err, ErrPurchaseProductUnmapped) {
					return err
				}
				if err := s.recordStoreProductIssue(ctx, sub, current.Transaction); err != nil {
					return err
				}
			}
		}
		historyApplied := in.History == nil
		historyComplete := in.History == nil
		if in.History != nil {
			if in.History.ExpectedRevision != sub.HistoryRevision {
				if err := s.publisher.EnqueueSubscriptionSync(ctx, sub.ID); err != nil {
					return err
				}
			} else {
				historyApplied = true
				for i := range in.History.Transactions {
					tx := in.History.Transactions[i]
					if tx.OriginalTransactionID != sub.ChannelRef || tx.Channel != sub.Channel || tx.ChannelApp != sub.ChannelApp {
						continue
					}
					if err := s.applyStoreTransaction(ctx, store, sub, tx); err != nil {
						return err
					}
					if tx.RevocationDate != nil {
						kind := "REFUND"
						if tx.Ownership == OwnershipFamilyShared {
							kind = "REVOKE"
						}
						event := &StoreEvent{Kind: kind, Transaction: tx, ObservedAt: tx.SignedDate}
						noteEvent(event)
						if err := s.applyStoreEvent(ctx, sub, event); err != nil {
							return err
						}
					} else {
						event, err := s.applyHistoryReverse(ctx, sub, tx)
						if err != nil {
							return err
						}
						if event != nil {
							noteEvent(event)
						}
					}
				}
				sub.HistoryRevision = in.History.Revision
				historyComplete = !in.History.HasMore
				if in.History.HasMore {
					if err := s.publisher.EnqueueSubscriptionSync(ctx, sub.ID); err != nil {
						return err
					}
				}
			}
		}
		if err := s.applyStoreTransaction(ctx, store, sub, current.Transaction); err != nil {
			return err
		}
		if current.Transaction.RevocationDate != nil {
			kind := "REFUND"
			if current.Transaction.Ownership == OwnershipFamilyShared {
				kind = "REVOKE"
			}
			event := &StoreEvent{Kind: kind, Transaction: current.Transaction, ObservedAt: current.ObservedAt}
			noteEvent(event)
			if err := s.applyStoreEvent(ctx, sub, event); err != nil {
				return err
			}
		}
		if in.Event != nil {
			noteEvent(in.Event)
			if err := s.applyStoreTransaction(ctx, store, sub, in.Event.Transaction); err != nil {
				return err
			}
			if err := s.applyStoreEvent(ctx, sub, in.Event); err != nil {
				return err
			}
		}
		if in.ClaimUnclaimed {
			notifications, err := s.notifications.LockClaimable(ctx, sub.Channel, sub.ChannelRef)
			if err != nil {
				return err
			}
			for _, n := range notifications {
				if n.Notification.StoreEvent == nil {
					if err := s.notifications.FinishNotification(ctx, n.ID, NotificationDone, "", s.now()); err != nil {
						return err
					}
					continue
				}
				event := n.Notification.StoreEvent
				noteEvent(event)
				if err := s.applyStoreTransaction(ctx, store, sub, event.Transaction); err != nil {
					return err
				}
				if err := s.applyStoreEvent(ctx, sub, event); err != nil {
					return err
				}
				if err := s.notifications.FinishNotification(ctx, n.ID, NotificationDone, "", s.now()); err != nil {
					return err
				}
			}
		}
		currentToApply := *current
		if latestCurrentEventKind == "REFUND_REVERSED" && currentToApply.Status == SubscriptionRevoked && !current.ObservedAt.After(latestCurrentEventObserved) {
			currentToApply.Status = SubscriptionActive
			currentToApply.Transaction.RevocationDate = nil
		}
		if latestCurrentEventKind == "REFUND_REVERSED" ||
			!current.ObservedAt.Before(sub.ObservedAt) && !current.ObservedAt.Before(latestCurrentEventObserved) {
			if err := s.applyCurrentSubscription(ctx, store, sub, currentToApply, true); err != nil {
				if !errors.Is(err, ErrPurchaseProductUnmapped) {
					return err
				}
				if err := s.recordStoreProductIssue(ctx, sub, current.Transaction); err != nil {
					return err
				}
			}
		}
		if latestCurrentEventKind == "REFUND_REVERSED" && currentToApply.Status != SubscriptionRevoked {
			sub.ChannelRevokedAt = nil
		}
		if sub.ChannelRevokedAt != nil && sub.CurrentTransactionID == current.Transaction.TransactionID &&
			(in.Event == nil || in.Event.Kind != "REFUND_REVERSED") {
			sub.Status = SubscriptionRevoked
		}
		if sub.DeletedAt != nil {
			sub.AutoRenew, sub.Status, sub.NextSyncAt = false, SubscriptionExpired, nil
		}
		projected := isNew || historyApplied && historyComplete
		if projected {
			if err := s.projectSubscription(ctx, &before, sub, projectionEvent); err != nil {
				return err
			}
		}
		if err := s.recordDuplicateSubscription(ctx, sub); err != nil {
			return err
		}
		if !projected {
			// 投影以订阅行为 before 计算换档和恢复，所以没投影时行停在上次投影的状态，只推进历史游标。
			revision := sub.HistoryRevision
			*sub = before
			sub.HistoryRevision = revision
		}
		now := s.now()
		sub.SyncedAt, sub.SyncError = &now, ""
		sub.NextSyncAt = nextSubscriptionSync(sub, now)
		if err := s.subscriptions.SaveSubscription(ctx, sub); err != nil {
			return err
		}
		if in.NotificationID != "" {
			return s.notifications.FinishNotification(ctx, in.NotificationID, NotificationDone, "", now)
		}
		return nil
	})
}

func subscriptionSyncErrorType(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, ErrPurchaseOwnedByOther), errors.Is(err, ErrSubscriptionTaken):
		return "ownership_conflict"
	case errors.Is(err, ErrPurchaseProductUnmapped):
		return "product_unmapped"
	case errors.Is(err, ErrPurchaseInvalid):
		return "invalid"
	case errors.Is(err, ErrStoreUnavailable), errors.Is(err, ErrChannelUnavailable):
		return "unavailable"
	default:
		return "internal"
	}
}

// domainSubscriptionFor 只从当前签名快照创建订阅，History 和通知不会另建一条链。
func domainSubscriptionFor(current *StoreSnapshot, product *Product, ownerID string) Subscription {
	return Subscription{ID: newID(), UserID: ownerID, ProductID: product.ID, ProductCode: product.Code, TierGroup: currentTierGroup(product),
		Channel: current.Transaction.Channel, ChannelApp: current.ChannelApp, ChannelRef: current.Ref, ChannelGroup: current.ChannelGroup,
		Status: current.Status, AutoRenew: current.Renewal.AutoRenew, Ownership: current.Transaction.Ownership,
		Sandbox: current.Transaction.Sandbox, CurrentTransactionID: current.Transaction.TransactionID,
		CurrentPeriodStart: current.Transaction.PurchaseDate, CurrentPeriodEnd: timeOrZero(current.Transaction.ExpiresDate),
		ObservedAt: current.ObservedAt}
}

func currentTierGroup(p *Product) string {
	group, _, _ := p.Tier()
	return group
}

func timeOrZero(v *time.Time) time.Time {
	if v == nil {
		return time.Time{}
	}
	return *v
}

func (s *Service) verifyStoreOwnership(ctx context.Context, sub *Subscription, tx StoreTransaction, isNew bool) error {
	if tx.AppAccountToken == "" {
		return nil
	}
	id, ok := normalizeUUID(tx.AppAccountToken)
	if !ok {
		return ErrPurchaseInvalid
	}
	o, err := s.orders.Get(ctx, id)
	if errors.Is(err, ErrOrderNotFound) {
		if isNew {
			return ErrPurchaseInvalid
		}
		return s.recordIssue(ctx, &Issue{Kind: IssueOwnershipConflict, DedupeKey: "unknown_store_token:" + sub.ID + ":" + tx.TransactionID,
			UserID: sub.UserID, Detail: "signed transaction has an unknown appAccountToken; existing subscription ownership was retained"})
	}
	if err != nil {
		return err
	}
	if o.UserID != sub.UserID {
		return ErrPurchaseOwnedByOther
	}
	return nil
}

func (s *Service) applyCurrentSubscription(ctx context.Context, store Store, sub *Subscription, current StoreSnapshot, reapply bool) error {
	mapped, _, product, err := s.mapStoreProduct(ctx, store, current.Transaction)
	if err != nil {
		return err
	}
	if !mapped {
		return ErrPurchaseProductUnmapped
	}
	superseded, err := s.storeSnapshotSupersededByReverse(ctx, current)
	if err != nil {
		return err
	}
	if superseded {
		return nil
	}
	if !reapply && current.ObservedAt.Equal(sub.ObservedAt) && sub.ID != "" && sub.ChannelRevokedAt == nil &&
		(sub.CurrentTransactionID != current.Transaction.TransactionID || sub.Status != current.Status) {
		return s.recordIssue(ctx, &Issue{Kind: IssueOwnershipConflict, DedupeKey: "contradictory_store_snapshot:" + sub.ID + ":" + current.ObservedAt.String(),
			UserID: sub.UserID, Detail: "same signedDate returned contradictory subscription snapshots"})
	}
	previousTxn, previousStatus, previousEnded := sub.CurrentTransactionID, sub.Status, sub.EndedAt
	sub.ProductID, sub.ProductCode, sub.TierGroup = product.ID, product.Code, currentTierGroup(product)
	sub.ChannelGroup, sub.Status, sub.AutoRenew = current.ChannelGroup, current.Status, current.Renewal.AutoRenew
	sub.Ownership, sub.Sandbox = current.Transaction.Ownership, current.Transaction.Sandbox
	sub.CurrentTransactionID = current.Transaction.TransactionID
	sub.CurrentPeriodStart, sub.CurrentPeriodEnd = current.Transaction.PurchaseDate, timeOrZero(current.Transaction.ExpiresDate)
	sub.ObservedAt = current.ObservedAt
	sub.GraceUntil = nil
	if current.Status == SubscriptionGrace {
		sub.GraceUntil = current.Renewal.GraceUntil
	}
	if previousTxn != current.Transaction.TransactionID {
		sub.ChannelRevokedAt = nil
	}
	if current.Transaction.RevocationDate != nil {
		sub.ChannelRevokedAt = current.Transaction.RevocationDate
	}
	sub.EndedAt = nil
	switch current.Status {
	case SubscriptionExpired:
		at := sub.CurrentPeriodEnd
		sub.EndedAt = &at
	case SubscriptionRevoked:
		at := current.ObservedAt
		switch {
		case sub.ChannelRevokedAt != nil:
			at = *sub.ChannelRevokedAt
		case previousStatus == SubscriptionRevoked && previousTxn == current.Transaction.TransactionID && previousEnded != nil:
			at = *previousEnded
		}
		sub.EndedAt = &at
	}
	sub.PendingProductID, sub.PendingProductCode = "", ""
	if current.Renewal.AutoRenew && current.Renewal.AutoRenewProductRef != "" && current.Renewal.AutoRenewProductRef != current.ProductRef {
		pendingTx := current.Transaction
		pendingTx.ProductRef = current.Renewal.AutoRenewProductRef
		mapped, _, pending, err := s.mapStoreProduct(ctx, store, pendingTx)
		if err != nil {
			return err
		}
		if !mapped {
			return s.recordStoreProductIssue(ctx, sub, pendingTx)
		}
		group, _, _ := pending.Tier()
		if group != sub.TierGroup || pending.Kind != ProductSubscription {
			return ErrPurchaseInvalid
		}
		sub.PendingProductID, sub.PendingProductCode = pending.ID, pending.Code
	}
	return nil
}

func (s *Service) storeSnapshotSupersededByReverse(ctx context.Context, current StoreSnapshot) (bool, error) {
	if current.Status != SubscriptionRevoked && current.Transaction.RevocationDate == nil {
		return false, nil
	}
	order, err := s.orders.OrderByChannelTxn(ctx, current.Transaction.Channel, current.Transaction.TransactionID)
	if errors.Is(err, ErrOrderNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	refund, err := s.refunds.RefundByKey(ctx, order.ID, "channel:"+current.Transaction.TransactionID)
	if errors.Is(err, ErrRefundNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return refund.Status == RefundReversed && refund.ObservedAt != nil && !current.ObservedAt.After(*refund.ObservedAt), nil
}

func (s *Service) mapStoreProduct(ctx context.Context, store Store, tx StoreTransaction) (bool, *Listing, *Product, error) {
	listing, err := s.catalog.ListingByExternalRef(ctx, tx.Channel, tx.ChannelApp, store.ProductKey(tx.ProductRef))
	if errors.Is(err, ErrListingNotFound) {
		return false, nil, nil, nil
	}
	if err != nil {
		return false, nil, nil, err
	}
	product, err := s.catalog.GetProduct(ctx, listing.ProductID)
	if err != nil {
		return false, nil, nil, err
	}
	if product.Kind != ProductSubscription {
		return false, nil, nil, ErrPurchaseInvalid
	}
	return true, listing, product, nil
}

func (s *Service) recordStoreProductIssue(ctx context.Context, sub *Subscription, tx StoreTransaction) error {
	detail, _ := json.Marshal(tx)
	return s.recordIssue(ctx, &Issue{Kind: IssueStoreProductUnmapped, DedupeKey: "store_product_unmapped:" + tx.Channel + ":" + tx.ChannelApp + ":" + tx.ProductRef + ":" + tx.TransactionID,
		UserID: sub.UserID, NotificationID: "", Detail: string(detail)})
}

func (s *Service) applyStoreTransaction(ctx context.Context, store Store, sub *Subscription, tx StoreTransaction) error {
	if tx.OriginalTransactionID != sub.ChannelRef || tx.Channel != sub.Channel || tx.ChannelApp != sub.ChannelApp {
		return ErrPurchaseInvalid
	}
	mapped, listing, product, err := s.mapStoreProduct(ctx, store, tx)
	if err != nil {
		return err
	}
	if !mapped {
		return s.recordStoreProductIssue(ctx, sub, tx)
	}
	if tx.ExpiresDate == nil || tx.TransactionID == "" || tx.PurchaseDate.IsZero() {
		return ErrPurchaseInvalid
	}
	o, err := s.orders.LockByChannelTxn(ctx, tx.Channel, tx.TransactionID)
	if err == nil && o.UserID != sub.UserID {
		return ErrPurchaseOwnedByOther
	}
	bound := err == nil && o.Origin == OrderOriginClient
	if errors.Is(err, ErrOrderNotFound) && tx.AppAccountToken != "" {
		if id, ok := normalizeUUID(tx.AppAccountToken); ok {
			prepared, lockErr := s.orders.Lock(ctx, id)
			switch {
			case errors.Is(lockErr, ErrOrderNotFound):
			case lockErr != nil:
				return lockErr
			case prepared.UserID != sub.UserID:
				return ErrPurchaseOwnedByOther
			case prepared.Status == OrderPaid && prepared.ChannelTxnID != tx.TransactionID:
				// 续费交易沿用首购的 appAccountToken：预建订单已经属于首购交易，这里只用它证明归属，续费另建渠道订单。
			default:
				if err := validateStoreOrderBinding(prepared, sub, listing, tx); err != nil {
					return err
				}
				o, err, bound = prepared, nil, true
			}
		}
	}
	if err != nil && !errors.Is(err, ErrOrderNotFound) {
		return err
	}
	origin := OrderOriginChannel
	if bound {
		origin = OrderOriginClient
	}
	var kind OrderKind
	if o != nil && o.Status == OrderPaid && o.ChannelTxnID == tx.TransactionID && o.Kind != "" {
		kind = o.Kind
	} else {
		kind, err = s.storeOrderKind(ctx, sub, product.ID)
		if err != nil {
			return err
		}
	}
	if o == nil || errors.Is(err, ErrOrderNotFound) {
		o = &Order{ID: newID(), UserID: sub.UserID, ProductID: product.ID, ProductCode: product.Code, ListingID: listing.ID,
			Kind: kind, Channel: tx.Channel, ChannelApp: tx.ChannelApp, Quantity: 1, IdempotencyKey: tx.Channel + ":" + tx.TransactionID,
			Origin: origin, Ownership: tx.Ownership, Sandbox: tx.Sandbox, ExpiresAt: tx.PurchaseDate}
		if err := s.orders.Create(ctx, o); err != nil {
			return err
		}
	}
	if o.Status == OrderPaid && o.ChannelTxnID != "" && o.ChannelTxnID != tx.TransactionID {
		return ErrPurchaseOwnedByOther
	}
	paidAt, start, end := tx.PurchaseDate, tx.PurchaseDate, *tx.ExpiresDate
	o.ProductID, o.ProductCode, o.ListingID, o.Kind = product.ID, product.Code, listing.ID, kind
	o.ListAmountCents, o.AmountCents, o.Currency, o.AmountKnown = tx.AmountCents, tx.AmountCents, tx.Currency, tx.AmountKnown
	o.Status, o.ChannelTxnID, o.PaidAt = OrderPaid, tx.TransactionID, &paidAt
	o.SubscriptionID, o.PeriodStart, o.PeriodEnd = sub.ID, &start, &end
	o.Origin, o.Ownership, o.Sandbox = origin, tx.Ownership, tx.Sandbox
	if origin == OrderOriginChannel {
		o.CreatedAt = tx.PurchaseDate
	}
	if err := s.orders.SaveStoreOrder(ctx, o); err != nil {
		return err
	}
	if sub.DeletedAt != nil {
		return s.recordIssue(ctx, &Issue{Kind: IssueDeletedUserTransaction, DedupeKey: "deleted_user_transaction:" + o.ID,
			UserID: sub.UserID, OrderID: o.ID, Detail: "store transaction recorded without recreating deleted entitlements"})
	}
	return nil
}

func validateStoreOrderBinding(o *Order, sub *Subscription, listing *Listing, tx StoreTransaction) error {
	if o.UserID != sub.UserID {
		return ErrPurchaseOwnedByOther
	}
	if o.Channel != tx.Channel || o.ChannelApp != tx.ChannelApp || o.ProductID != listing.ProductID || o.ListingID != listing.ID ||
		o.Quantity != 1 || o.Status == OrderPaid || o.SubscriptionID != "" && o.SubscriptionID != sub.ID {
		return ErrPurchaseInvalid
	}
	return nil
}

func (s *Service) storeOrderKind(ctx context.Context, sub *Subscription, productID string) (OrderKind, error) {
	orders, err := s.orders.OrdersBySubscription(ctx, sub.ID)
	if err != nil || len(orders) == 0 {
		return OrderKindPurchase, err
	}
	if orders[len(orders)-1].ProductID == productID {
		return OrderKindRenewal, nil
	}
	return OrderKindPurchase, nil
}

func (s *Service) applyHistoryReverse(ctx context.Context, sub *Subscription, tx StoreTransaction) (*StoreEvent, error) {
	o, err := s.orders.OrderByChannelTxn(ctx, tx.Channel, tx.TransactionID)
	if err != nil {
		return nil, nil
	}
	r, err := s.refunds.RefundByKey(ctx, o.ID, "channel:"+tx.TransactionID)

	if err != nil || r.Status != RefundSucceeded || r.ObservedAt == nil || !tx.SignedDate.After(*r.ObservedAt) {
		return nil, nil
	}
	event := &StoreEvent{Kind: "REFUND_REVERSED", Transaction: tx, ObservedAt: tx.SignedDate}
	return event, s.applyStoreEvent(ctx, sub, event)
}

func (s *Service) applyStoreEvent(ctx context.Context, sub *Subscription, event *StoreEvent) error {
	if !event.changesAccess() {
		return nil
	}
	tx := event.Transaction
	o, err := s.orders.OrderByChannelTxn(ctx, tx.Channel, tx.TransactionID)
	if errors.Is(err, ErrOrderNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if event.Kind == "REVOKE" {
		at := event.ObservedAt
		if tx.RevocationDate != nil {
			at = *tx.RevocationDate
		}
		applied, err := s.subscriptions.RecordRevocation(ctx, &StoreRevocation{ID: newID(), OrderID: o.ID, UserID: o.UserID,
			Channel: tx.Channel, TransactionID: tx.TransactionID, ObservedAt: event.ObservedAt, RevokedAt: at})
		if err != nil {
			return err
		}
		if applied && sub.CurrentTransactionID == tx.TransactionID {
			sub.Status, sub.ChannelRevokedAt, sub.EndedAt = SubscriptionRevoked, &at, &at
		}
		return nil
	}
	key := "channel:" + tx.TransactionID
	r, err := s.refunds.RefundByKey(ctx, o.ID, key)
	if err != nil && !errors.Is(err, ErrRefundNotFound) {
		return err
	}
	isNew := errors.Is(err, ErrRefundNotFound)
	if isNew {
		r = &Refund{ID: newID(), OrderID: o.ID, UserID: o.UserID, Channel: o.Channel, Initiator: RefundByChannel,
			IdempotencyKey: key, ChannelRefundID: tx.TransactionID, AmountKnown: false, RevokesAccess: true}
	}
	if r.ObservedAt != nil && event.ObservedAt.Before(*r.ObservedAt) {
		return nil
	}
	if r.Status == RefundReversed && event.Kind != "REFUND_REVERSED" && !event.ObservedAt.After(*r.ObservedAt) {
		return nil
	}
	observed := event.ObservedAt
	r.ObservedAt = &observed
	switch event.Kind {
	case "REFUND":
		if r.Status == RefundSucceeded && !isNew {
			return nil
		}
		r.Status = RefundSucceeded
		r.RevokesAccess = true
		r.ReversedAt = nil
		at := observed
		if tx.RevocationDate != nil {
			at = *tx.RevocationDate
		}
		r.SucceededAt = &at
		if sub.CurrentTransactionID == tx.TransactionID {
			sub.Status = SubscriptionRevoked
			sub.ChannelRevokedAt, sub.EndedAt = &at, &at
		}
	case "REFUND_REVERSED":
		if r.Status == RefundReversed && !isNew {
			return nil
		}
		r.Status = RefundReversed
		r.ReversedAt = &observed
		if sub.CurrentTransactionID == tx.TransactionID {
			sub.ChannelRevokedAt = nil
		}
	}
	if isNew {
		if err := s.refunds.CreateRefund(ctx, r); err != nil {
			return err
		}
	} else {
		locked, err := s.refunds.LockRefund(ctx, r.ID)
		if err != nil {
			return err
		}
		if locked.Status == r.Status && locked.ObservedAt != nil && !event.ObservedAt.After(*locked.ObservedAt) {
			return nil
		}
		if locked.Status == RefundSucceeded && r.Status == RefundReversed {
			changed, err := s.refunds.ReverseRefund(ctx, r)
			if err != nil || !changed {
				return err
			}
			if locked.AmountKnown && locked.AmountCents > 0 {
				return s.orders.AddRefunded(ctx, o.ID, -locked.AmountCents)
			}
			return nil
		}
		r.CreatedAt = locked.CreatedAt
		if err := s.refunds.SaveRefund(ctx, r); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) recordDuplicateSubscription(ctx context.Context, sub *Subscription) error {
	if sub.DeletedAt != nil {
		return nil
	}
	subs, err := s.subscriptions.SubscriptionsByUser(ctx, sub.UserID)
	if err != nil {
		return err
	}
	for _, other := range subs {
		if other.ID != sub.ID && other.DeletedAt == nil && other.TierGroup == sub.TierGroup && other.Ownership == OwnershipPurchased &&
			other.AutoRenew && sub.Ownership == OwnershipPurchased && sub.AutoRenew && other.Status == SubscriptionActive && sub.Status == SubscriptionActive {
			return s.recordIssue(ctx, &Issue{Kind: IssueDuplicateSubscription, DedupeKey: "duplicate_subscription:" + sub.UserID + ":" + sub.TierGroup + ":" + sub.ID + ":" + other.ID,
				UserID: sub.UserID, Detail: fmt.Sprintf("subscriptions %s and %s are both paid and auto-renewing", sub.ID, other.ID)})
		}
	}
	return nil
}

func nextSubscriptionSync(sub *Subscription, now time.Time) *time.Time {
	if sub.DeletedAt != nil {
		return nil
	}
	var next time.Time
	switch sub.Status {
	case SubscriptionActive:
		next = now.Add(24 * time.Hour)
		accessEnd := sub.CurrentPeriodEnd
		if sub.GraceUntil != nil && sub.GraceUntil.After(accessEnd) {
			accessEnd = *sub.GraceUntil
		}
		if at := accessEnd.Add(time.Minute); at.Before(next) {
			next = at
		}
	case SubscriptionGrace, SubscriptionOnHold:
		next = now.Add(time.Hour)
	case SubscriptionExpired, SubscriptionRevoked:
		if sub.EndedAt == nil || now.Sub(*sub.EndedAt) > 30*24*time.Hour {
			return nil
		}
		next = now.Add(24 * time.Hour)
	}
	return &next
}

func subscriptionEventReason(before, after *Subscription) string {
	if after.Status == SubscriptionRevoked {
		return events.ReasonRevoked
	}
	if before.Status == SubscriptionRevoked {
		return "restored"
	}
	if before.CurrentTransactionID != after.CurrentTransactionID {
		if before.ProductID != after.ProductID {
			return "upgrade"
		}
		return "renewal"
	}
	return events.ReasonPurchase
}
