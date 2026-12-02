package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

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

func (r *OrderRepository) DependentsByOrder(ctx context.Context, upgradedID string) ([]domain.OrderUpgrade, error) {
	return r.upgrades(ctx, `WHERE upgraded_id = $1 ORDER BY card_id, order_id`, upgradedID)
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

func (r *QuotaRepository) ReadAllowancesBySource(ctx context.Context, sourceType domain.SourceType, sourceID string) ([]*domain.Allowance, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+allowanceColumns+` FROM quota_allowances
		WHERE source_type = $1 AND source_id = $2 ORDER BY id`, sourceType, sourceID)
	if err != nil {
		return nil, fmt.Errorf("postgres: read quota allowances: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanAllowance)
	if err != nil {
		return nil, fmt.Errorf("postgres: read quota allowances: %w", err)
	}
	return items, nil
}

func (r *QuotaRepository) ReadBucketsBySources(ctx context.Context, sourceType domain.SourceType, sourceIDs []string) ([]*domain.Bucket, error) {
	if len(sourceIDs) == 0 {
		return []*domain.Bucket{}, nil
	}
	return r.buckets(ctx, `SELECT `+bucketColumns+` FROM quota_buckets
		WHERE source_id = ANY($2) AND source_type = $1 ORDER BY id`, sourceType, sourceIDs)
}

func (r *EntitlementRepository) UserSegments(ctx context.Context, userID string) ([]*domain.Segment, error) {
	return r.segments(ctx, `SELECT `+segmentColumns+` FROM entitlement_segments WHERE user_id = $1 ORDER BY starts_at, id`, userID)
}

func (r *QuotaRepository) GetAllowance(ctx context.Context, id string) (*domain.Allowance, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+allowanceColumns+` FROM quota_allowances WHERE id = $1`, id)
	if err != nil {
		return nil, fmt.Errorf("postgres: get quota allowance: %w", err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanAllowance)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrAllowanceNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: get quota allowance: %w", err)
	}
	return v, nil
}

func (r *QuotaRepository) AllowancesByUser(ctx context.Context, userID string) ([]*domain.Allowance, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+allowanceColumns+` FROM quota_allowances WHERE user_id = $1 ORDER BY anchor_at, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("postgres: list user quota allowances: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanAllowance)
	if err != nil {
		return nil, fmt.Errorf("postgres: list user quota allowances: %w", err)
	}
	return items, nil
}

func (r *QuotaRepository) GetBucket(ctx context.Context, id string) (*domain.Bucket, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+bucketColumns+` FROM quota_buckets WHERE id = $1`, id)
	if err != nil {
		return nil, fmt.Errorf("postgres: get quota bucket: %w", err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanBucket)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrBucketNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: get quota bucket: %w", err)
	}
	return v, nil
}

func (r *QuotaRepository) RevokeBucketByStaff(ctx context.Context, id string, at time.Time, staffID, reason string) error {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE quota_buckets SET revoked_at = $2, revoked_by = NULLIF($3, '')::uuid, revoke_reason = $4, updated_at = now() WHERE id = $1`, id, at, staffID, reason)
	if err != nil {
		return fmt.Errorf("postgres: revoke quota bucket by staff: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrBucketNotFound
	}
	return nil
}

func (r *QuotaRepository) UserBuckets(ctx context.Context, userID string, remainingOnly bool, p page.Request) (page.Result[*domain.Bucket], error) {
	var w platformpg.Where
	w.Eq("user_id", userID)
	if remainingOnly {
		w.Gt("remaining", 0)
		w.IsNull("revoked_at", true)
	}
	return platformpg.ListPage(ctx, r.handle.Resolve(ctx), "quota_buckets", bucketColumns, w, page.Sort{Field: "created_at", Desc: true}, p, scanBucket)
}

func (r *QuotaRepository) DebtsByUser(ctx context.Context, userID string) ([]*domain.Debt, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT usage_id, user_id, key, amount, remaining, created_at FROM quota_debts WHERE user_id = $1 AND remaining > 0 ORDER BY created_at, usage_id`, userID)
	if err != nil {
		return nil, fmt.Errorf("postgres: list user quota debts: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*domain.Debt, error) {
		var v domain.Debt
		err := row.Scan(&v.UsageID, &v.UserID, &v.Key, &v.Amount, &v.Remaining, &v.CreatedAt)
		return &v, err
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: list user quota debts: %w", err)
	}
	return items, nil
}
