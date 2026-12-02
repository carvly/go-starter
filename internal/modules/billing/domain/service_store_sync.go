package domain

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

func (s *Service) handleStoreNotification(ctx context.Context, n *ChannelNotification) error {
	if n.Notification.Type == "CONSUMPTION_REQUEST" {
		return s.finishStoreNotificationWithoutTransaction(ctx, n.ID)
	}
	event := n.Notification.StoreEvent
	if event == nil {
		return s.finishStoreNotificationWithoutTransaction(ctx, n.ID)
	}
	ownerID, err := s.storeNotificationOwner(ctx, event.Transaction)
	if errors.Is(err, ErrPurchaseOwnedByOther) {
		return s.failStoreNotification(ctx, n.ID, IssueOwnershipConflict, err)
	}
	if err != nil {
		return err
	}
	if ownerID == "" {
		return s.uow.Run(ctx, func(ctx context.Context) error {
			locked, err := s.notifications.LockNotification(ctx, n.ID)
			if errors.Is(err, ErrChannelNotificationNotFound) {
				return nil
			}
			if err != nil || locked.Status != NotificationPending {
				return err
			}
			return s.notifications.FinishNotification(ctx, n.ID, NotificationUnclaimed, "", s.now())
		})
	}
	store, err := s.subscriptionSource(n.Channel)
	if err != nil {
		return err
	}
	var revision string
	if sub, err := s.subscriptions.SubscriptionByChannelRef(ctx, n.Channel, event.Transaction.ChannelApp, event.Transaction.OriginalTransactionID); err == nil {
		revision = sub.HistoryRevision
	} else if !errors.Is(err, ErrSubscriptionNotFound) {
		return err
	}
	current, err := store.Status(ctx, event.Transaction.OriginalTransactionID, event.Transaction.ChannelGroup)
	if err != nil {
		return err
	}
	history, err := store.History(ctx, event.Transaction.OriginalTransactionID, event.Transaction.ChannelGroup, revision)
	if errors.Is(err, ErrInvalidHistoryRevision) {
		if resetErr := s.resetSubscriptionRevision(ctx, n.Channel, event.Transaction.ChannelApp, event.Transaction.OriginalTransactionID, revision); resetErr != nil {
			return errors.Join(err, resetErr)
		}
		return err
	}
	if err != nil {
		return err
	}
	err = s.ApplyStoreState(ctx, ApplyStoreStateInput{OwnerID: ownerID, Current: &current, History: &history, Event: event, NotificationID: n.ID})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrPurchaseOwnedByOther):
		return s.failStoreNotification(ctx, n.ID, IssueOwnershipConflict, err)
	case errors.Is(err, ErrPurchaseProductUnmapped):
		return s.failStoreNotification(ctx, n.ID, IssueStoreProductUnmapped, err)
	case errors.Is(err, ErrPurchaseInvalid):
		return s.failStoreNotification(ctx, n.ID, IssueNotificationFailed, err)
	default:
		return err
	}
}

func (s *Service) finishStoreNotificationWithoutTransaction(ctx context.Context, id string) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
		n, err := s.notifications.LockNotification(ctx, id)
		if errors.Is(err, ErrChannelNotificationNotFound) {
			return nil
		}
		if err != nil || n.Status != NotificationPending {
			return err
		}
		return s.notifications.FinishNotification(ctx, id, NotificationDone, "", s.now())
	})
}

func (s *Service) storeNotificationOwner(ctx context.Context, tx StoreTransaction) (string, error) {
	owner := ""
	set := func(candidate string) error {
		if candidate == "" {
			return nil
		}
		if owner != "" && owner != candidate {
			return ErrPurchaseOwnedByOther
		}
		owner = candidate
		return nil
	}
	if tx.AppAccountToken != "" {
		id, ok := normalizeUUID(tx.AppAccountToken)
		if !ok {
			return "", ErrPurchaseInvalid
		}
		if order, err := s.orders.Get(ctx, id); err == nil {
			if err := set(order.UserID); err != nil {
				return "", err
			}
		} else if !errors.Is(err, ErrOrderNotFound) {
			return "", err
		}
	}
	if order, err := s.orders.OrderByChannelTxn(ctx, tx.Channel, tx.TransactionID); err == nil {
		if err := set(order.UserID); err != nil {
			return "", err
		}
	} else if !errors.Is(err, ErrOrderNotFound) {
		return "", err
	}
	if sub, err := s.subscriptions.SubscriptionByChannelRef(ctx, tx.Channel, tx.ChannelApp, tx.OriginalTransactionID); err == nil {
		if err := set(sub.UserID); err != nil {
			return "", err
		}
	} else if !errors.Is(err, ErrSubscriptionNotFound) {
		return "", err
	}
	return owner, nil
}

func (s *Service) failStoreNotification(ctx context.Context, id string, kind IssueKind, cause error) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
		n, err := s.notifications.LockNotification(ctx, id)
		if errors.Is(err, ErrChannelNotificationNotFound) {
			return nil
		}
		if err != nil || n.Status != NotificationPending {
			return err
		}
		return s.failNotification(ctx, n, kind, cause.Error())
	})
}

func (s *Service) resetSubscriptionRevision(ctx context.Context, channel, app, ref, expected string) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
		sub, err := s.subscriptions.LockSubscriptionByChannelRef(ctx, channel, app, ref)
		if errors.Is(err, ErrSubscriptionNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if sub.HistoryRevision != expected {
			return nil
		}
		sub.HistoryRevision = ""
		if err := s.subscriptions.SaveSubscription(ctx, sub); err != nil {
			return err
		}
		return s.publisher.EnqueueSubscriptionSync(ctx, sub.ID)
	})
}

func (s *Service) SyncSubscription(ctx context.Context, id string) error {
	sub, err := s.subscriptions.GetSubscription(ctx, id)
	if errors.Is(err, ErrSubscriptionNotFound) {
		return nil
	}
	if err != nil || sub.DeletedAt != nil {
		return err
	}
	store, err := s.subscriptionSource(sub.Channel)
	if err != nil {
		return s.recordSubscriptionSyncError(ctx, sub.ID, err)
	}
	current, err := store.Status(ctx, sub.ChannelRef, sub.ChannelGroup)
	if err == nil {
		var history StoreHistoryPage
		history, err = store.History(ctx, sub.ChannelRef, sub.ChannelGroup, sub.HistoryRevision)
		if errors.Is(err, ErrInvalidHistoryRevision) {
			return s.resetSubscriptionRevision(ctx, sub.Channel, sub.ChannelApp, sub.ChannelRef, sub.HistoryRevision)
		}
		if err == nil {
			applyErr := s.ApplyStoreState(ctx, ApplyStoreStateInput{OwnerID: sub.UserID, Current: &current, History: &history})
			if applyErr == nil {
				return nil
			}
			return s.recordSubscriptionSyncError(ctx, sub.ID, applyErr)
		}
	}
	return s.recordSubscriptionSyncError(ctx, sub.ID, err)
}

func (s *Service) recordSubscriptionSyncError(ctx context.Context, id string, syncErr error) error {
	if syncErr == nil {
		return nil
	}
	writeErr := s.uow.Run(ctx, func(ctx context.Context) error {
		sub, err := s.subscriptions.LockSubscription(ctx, id)
		if errors.Is(err, ErrSubscriptionNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		sub.SyncError = syncErr.Error()
		now := s.now()
		lastSuccess := sub.CreatedAt
		if sub.SyncedAt != nil {
			lastSuccess = *sub.SyncedAt
		}
		if now.Sub(lastSuccess) >= 24*time.Hour {
			if err := s.recordIssue(ctx, &Issue{Kind: IssueSubscriptionSyncFailed, DedupeKey: "subscription_sync_failed:" + sub.ID,
				UserID: sub.UserID, Detail: fmt.Sprintf("subscription has not synchronized successfully for 24h: %s", sub.SyncError)}); err != nil {
				return err
			}
		}
		return s.subscriptions.SaveSubscription(ctx, sub)
	})
	return errors.Join(syncErr, writeErr)
}

func (s *Service) SyncDueSubscriptions(ctx context.Context) (int, error) {
	ids, err := s.subscriptions.DueSubscriptions(ctx, s.now(), dueBatch)
	if err != nil {
		return 0, err
	}
	return sweep(ctx, ids, func(ctx context.Context, id string) error {
		err := s.uow.Run(ctx, func(ctx context.Context) error { return s.publisher.EnqueueSubscriptionSync(ctx, id) })
		if err != nil {
			s.log().ErrorContext(ctx, "billing: enqueue subscription sync failed", slog.String("subscription_id", id), slog.Any("error", err))
		}
		return err
	})
}

func (s *Service) EnqueueSubscriptionSync(ctx context.Context, id string) error {
	if _, err := s.subscriptions.GetSubscription(ctx, id); err != nil {
		return err
	}
	return s.uow.Run(ctx, func(ctx context.Context) error { return s.publisher.EnqueueSubscriptionSync(ctx, id) })
}
