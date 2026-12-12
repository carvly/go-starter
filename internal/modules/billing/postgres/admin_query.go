package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
	platformpg "app.local/internal/platform/postgres"
)

func enumStrings[T ~string](values []T) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		out = append(out, string(v))
	}
	return out
}

func eqNonEmpty(w *platformpg.Where, col, v string) {
	if v != "" {
		w.Eq(col, v)
	}
}

func (r *OrderRepository) ListOrders(ctx context.Context, f domain.OrderFilter, s page.Sort, p page.Request) (page.Result[*domain.Order], error) {
	var w platformpg.Where
	eqNonEmpty(&w, "user_id", f.UserID)
	eqNonEmpty(&w, "id", f.OrderID)
	eqNonEmpty(&w, "channel_txn_id", f.ChannelTxnID)
	eqNonEmpty(&w, "product_id", f.ProductID)
	w.In("status", enumStrings(f.Status))
	w.In("kind", enumStrings(f.Kind))
	w.In("channel", f.Channel)
	w.Range("created_at", f.CreatedAtFrom, f.CreatedAtTo)
	return platformpg.ListPage(ctx, r.handle.Resolve(ctx), "orders", orderColumns, w, s, p, scanOrder)
}

func (r *RefundRepository) ListRefunds(ctx context.Context, f domain.RefundFilter, s page.Sort, p page.Request) (page.Result[*domain.Refund], error) {
	var w platformpg.Where
	eqNonEmpty(&w, "user_id", f.UserID)
	eqNonEmpty(&w, "order_id", f.OrderID)
	w.In("status", enumStrings(f.Status))
	w.In("channel", f.Channel)
	w.Range("created_at", f.CreatedAtFrom, f.CreatedAtTo)
	return platformpg.ListPage(ctx, r.handle.Resolve(ctx), "refunds", refundColumns, w, s, p, scanRefund)
}

const issueColumns = `id, kind, dedupe_key, coalesce(user_id::text, ''), coalesce(order_id::text, ''), coalesce(refund_id::text, ''),
	coalesce(notification_id::text, ''), detail, status, coalesce(resolved_by::text, ''), resolution, resolved_at, created_at`

func scanIssue(row pgx.CollectableRow) (*domain.Issue, error) {
	var v domain.Issue
	err := row.Scan(&v.ID, &v.Kind, &v.DedupeKey, &v.UserID, &v.OrderID, &v.RefundID, &v.NotificationID, &v.Detail, &v.Status,
		&v.ResolvedBy, &v.Resolution, &v.ResolvedAt, &v.CreatedAt)
	return &v, err
}

func (r *IssueRepository) PageIssues(ctx context.Context, f domain.IssueFilter, p page.Request) (page.Result[*domain.Issue], error) {
	var w platformpg.Where
	w.In("kind", enumStrings(f.Kind))
	w.In("status", enumStrings(f.Status))
	return platformpg.ListPage(ctx, r.handle.Resolve(ctx), "payment_issues", issueColumns, w, page.Sort{Field: "created_at", Desc: true}, p, scanIssue)
}

func (r *IssueRepository) IssuesByOrder(ctx context.Context, orderID string) ([]*domain.Issue, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+issueColumns+` FROM payment_issues WHERE order_id = $1 ORDER BY created_at, id`, orderID)
	if err != nil {
		return nil, fmt.Errorf("postgres: list payment issues by order: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanIssue)
	if err != nil {
		return nil, fmt.Errorf("postgres: list payment issues by order: %w", err)
	}
	return items, nil
}

func (r *IssueRepository) IssuesByUser(ctx context.Context, userID string) ([]*domain.Issue, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+issueColumns+` FROM payment_issues WHERE user_id = $1 ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("postgres: list payment issues by user: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanIssue)
	if err != nil {
		return nil, fmt.Errorf("postgres: list payment issues by user: %w", err)
	}
	return items, nil
}

const notificationColumns = `id, channel, notification_id, order_number, payment, refund_number, refund, status, error,
	notification_type, transaction_id, original_transaction_id, store_event, received_at, processed_at`

func scanNotification(row pgx.CollectableRow) (*domain.ChannelNotification, error) {
	return scanNotificationRow(row)
}

func scanNotificationRow(row interface{ Scan(...any) error }) (*domain.ChannelNotification, error) {
	var v domain.ChannelNotification
	var data, refundData, storeData []byte
	if err := row.Scan(&v.ID, &v.Channel, &v.Notification.NotificationID, &v.Notification.OrderNumber, &data, &v.Notification.RefundNumber, &refundData,
		&v.Status, &v.Error, &v.Notification.Type, &v.Notification.TransactionID, &v.Notification.OriginalTransactionID, &storeData,
		&v.ReceivedAt, &v.ProcessedAt); err != nil {
		return nil, err
	}
	if data != nil {
		var p payment
		if err := json.Unmarshal(data, &p); err != nil {
			return nil, fmt.Errorf("postgres: decode payment of channel notification %s: %w", v.ID, err)
		}
		v.Notification.Payment = &domain.PaymentResult{ChannelTxnID: p.ChannelTxnID, AmountCents: p.AmountCents, Currency: p.Currency, PaidAt: p.PaidAt}
	}
	if refundData != nil {
		var x refund
		if err := json.Unmarshal(refundData, &x); err != nil {
			return nil, fmt.Errorf("postgres: decode refund of channel notification %s: %w", v.ID, err)
		}
		v.Notification.Refund = &domain.ChannelRefund{State: x.State, ChannelRefundID: x.ChannelRefundID, AmountCents: x.AmountCents, SucceededAt: x.SucceededAt, Reason: x.Reason}
	}
	if storeData != nil {
		var event domain.StoreEvent
		if err := json.Unmarshal(storeData, &event); err != nil {
			return nil, fmt.Errorf("postgres: decode store event of channel notification %s: %w", v.ID, err)
		}
		v.Notification.StoreEvent = &event
	}
	return &v, nil
}

func (r *ChannelNotificationRepository) GetNotification(ctx context.Context, id string) (*domain.ChannelNotification, error) {
	v, err := scanNotificationRow(r.handle.Resolve(ctx).QueryRow(ctx, `SELECT `+notificationColumns+` FROM channel_notifications WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrChannelNotificationNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: get channel notification: %w", err)
	}
	return v, nil
}

func (r *ChannelNotificationRepository) ListNotifications(ctx context.Context, f domain.NotificationFilter, p page.Request) (page.Result[*domain.ChannelNotification], error) {
	var w platformpg.Where
	w.In("channel", f.Channel)
	w.In("status", enumStrings(f.Status))
	eqNonEmpty(&w, "order_number", f.OrderNumber)
	if f.Stuck {
		w.Range("received_at", nil, &f.StuckBefore)
	}
	return platformpg.ListPage(ctx, r.handle.Resolve(ctx), "channel_notifications", notificationColumns, w, page.Sort{Field: "received_at", Desc: true}, p, scanNotification)
}

func (r *ChannelNotificationRepository) NotificationsByOrder(ctx context.Context, orderNumber string) ([]*domain.ChannelNotification, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+notificationColumns+` FROM channel_notifications WHERE order_number = $1 ORDER BY received_at, id`, orderNumber)
	if err != nil {
		return nil, fmt.Errorf("postgres: list channel notifications by order: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanNotification)
	if err != nil {
		return nil, fmt.Errorf("postgres: list channel notifications by order: %w", err)
	}
	return items, nil
}

func (r *ChannelNotificationRepository) RequeueNotification(ctx context.Context, id string) error {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE channel_notifications SET status = $2, error = '', processed_at = NULL WHERE id = $1 AND status = $3`, id, domain.NotificationPending, domain.NotificationFailed)
	if err != nil {
		return fmt.Errorf("postgres: requeue channel notification: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotificationNotRetryable
	}
	return nil
}
