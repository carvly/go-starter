package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/dbtx"
	platformpg "app.local/internal/platform/postgres"
)

// RefundRepository 实现 domain.RefundRepository。
type RefundRepository struct {
	handle *dbtx.Handle
}

func NewRefundRepository(handle *dbtx.Handle) *RefundRepository {
	return &RefundRepository{handle: handle}
}

const refundColumns = `id, order_id, user_id, channel, amount_cents, currency, status, initiator, coalesce(staff_id::text, ''), reason,
	idempotency_key, channel_refund_id, failure, succeeded_at, created_at, updated_at`

func scanRefund(row pgx.CollectableRow) (*domain.Refund, error) {
	var v domain.Refund
	err := row.Scan(&v.ID, &v.OrderID, &v.UserID, &v.Channel, &v.AmountCents, &v.Currency, &v.Status, &v.Initiator, &v.StaffID, &v.Reason,
		&v.IdempotencyKey, &v.ChannelRefundID, &v.Failure, &v.SucceededAt, &v.CreatedAt, &v.UpdatedAt)
	return &v, err
}

func (r *RefundRepository) CreateRefund(ctx context.Context, v *domain.Refund) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO refunds (id, order_id, user_id, channel, amount_cents, currency, status, initiator, staff_id, reason, idempotency_key,
			channel_refund_id, failure, succeeded_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9, '')::uuid, $10, $11, $12, $13, $14, now(), now())
		RETURNING created_at, updated_at`,
		v.ID, v.OrderID, v.UserID, v.Channel, v.AmountCents, v.Currency, v.Status, v.Initiator, v.StaffID, v.Reason, v.IdempotencyKey,
		v.ChannelRefundID, v.Failure, v.SucceededAt).Scan(&v.CreatedAt, &v.UpdatedAt)
	if platformpg.UniqueViolation(err) == "uk_refunds_order_id_idempotency_key" {
		return domain.ErrRefundKeyTaken
	}
	if err != nil {
		return fmt.Errorf("postgres: create refund: %w", err)
	}
	return nil
}

func (r *RefundRepository) one(ctx context.Context, query string, args ...any) (*domain.Refund, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+refundColumns+` FROM refunds `+query, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: get refund: %w", err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanRefund)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrRefundNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: get refund: %w", err)
	}
	return v, nil
}

func (r *RefundRepository) GetRefund(ctx context.Context, id string) (*domain.Refund, error) {
	return r.one(ctx, `WHERE id = $1`, id)
}

func (r *RefundRepository) LockRefund(ctx context.Context, id string) (*domain.Refund, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	return r.one(ctx, `WHERE id = $1 FOR UPDATE`, id)
}

func (r *RefundRepository) RefundByKey(ctx context.Context, orderID, key string) (*domain.Refund, error) {
	return r.one(ctx, `WHERE order_id = $1 AND idempotency_key = $2`, orderID, key)
}

func (r *RefundRepository) RefundsByOrder(ctx context.Context, orderID string) ([]*domain.Refund, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+refundColumns+` FROM refunds WHERE order_id = $1 ORDER BY created_at, id`, orderID)
	if err != nil {
		return nil, fmt.Errorf("postgres: list refunds: %w", err)
	}
	v, err := pgx.CollectRows(rows, scanRefund)
	if err != nil {
		return nil, fmt.Errorf("postgres: list refunds: %w", err)
	}
	return v, nil
}

func (r *RefundRepository) SaveRefund(ctx context.Context, v *domain.Refund) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		UPDATE refunds SET status = $2, channel_refund_id = $3, failure = $4, succeeded_at = $5, updated_at = now()
		WHERE id = $1 RETURNING updated_at`, v.ID, v.Status, v.ChannelRefundID, v.Failure, v.SucceededAt).Scan(&v.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrRefundNotFound
	}
	if err != nil {
		return fmt.Errorf("postgres: save refund: %w", err)
	}
	return nil
}

func (r *RefundRepository) DueRefunds(ctx context.Context, before time.Time, limit int) ([]string, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT id FROM refunds WHERE status IN ('pending', 'abnormal') AND updated_at <= $1 ORDER BY updated_at, id LIMIT $2`, before, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: due refunds: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("postgres: due refunds: %w", err)
	}
	return ids, nil
}

// IssueRepository 实现 domain.IssueRepository。
type IssueRepository struct {
	handle *dbtx.Handle
}

func NewIssueRepository(handle *dbtx.Handle) *IssueRepository {
	return &IssueRepository{handle: handle}
}

func (r *IssueRepository) RecordIssue(ctx context.Context, v *domain.Issue) (bool, error) {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO payment_issues (id, kind, dedupe_key, user_id, order_id, refund_id, notification_id, detail, status, created_at)
		VALUES ($1, $2, $3, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid, NULLIF($6, '')::uuid, NULLIF($7, '')::uuid, $8, $9, now())
		ON CONFLICT (dedupe_key) DO NOTHING RETURNING created_at`,
		v.ID, v.Kind, v.DedupeKey, v.UserID, v.OrderID, v.RefundID, v.NotificationID, v.Detail, v.Status).Scan(&v.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("postgres: record payment issue: %w", err)
	}
	return true, nil
}

func (r *IssueRepository) ResolveIssue(ctx context.Context, id, staffID, resolution string, at time.Time) error {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE payment_issues SET status = $2, resolved_by = NULLIF($3, '')::uuid, resolution = $4, resolved_at = $5
		WHERE id = $1 AND status = $6`, id, domain.IssueResolved, staffID, resolution, at, domain.IssueOpen)
	if err != nil {
		return fmt.Errorf("postgres: resolve payment issue: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrIssueNotFound
	}
	return nil
}

func (r *IssueRepository) PageIssues(ctx context.Context, status domain.IssueStatus, cursor string, limit int) ([]*domain.Issue, string, error) {
	limit = pageLimit(limit)
	createdAt, id, hasCursor, err := platformpg.DecodeCursor(cursor)
	if err != nil {
		return nil, "", domain.ErrInvalidCursor
	}
	const cols = `id, kind, dedupe_key, coalesce(user_id::text, ''), coalesce(order_id::text, ''), coalesce(refund_id::text, ''),
		coalesce(notification_id::text, ''), detail, status, coalesce(resolved_by::text, ''), resolution, resolved_at, created_at`
	q := r.handle.Resolve(ctx)
	var rows pgx.Rows
	if hasCursor {
		rows, err = q.Query(ctx, `SELECT `+cols+` FROM payment_issues WHERE ($1 = '' OR status = $1) AND (created_at, id) < ($2, $3)
			ORDER BY created_at DESC, id DESC LIMIT $4`, string(status), createdAt, id, limit+1)
	} else {
		rows, err = q.Query(ctx, `SELECT `+cols+` FROM payment_issues WHERE ($1 = '' OR status = $1)
			ORDER BY created_at DESC, id DESC LIMIT $2`, string(status), limit+1)
	}
	if err != nil {
		return nil, "", fmt.Errorf("postgres: page payment issues: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*domain.Issue, error) {
		var v domain.Issue
		err := row.Scan(&v.ID, &v.Kind, &v.DedupeKey, &v.UserID, &v.OrderID, &v.RefundID, &v.NotificationID, &v.Detail, &v.Status,
			&v.ResolvedBy, &v.Resolution, &v.ResolvedAt, &v.CreatedAt)
		return &v, err
	})
	if err != nil {
		return nil, "", fmt.Errorf("postgres: page payment issues: %w", err)
	}
	if len(items) <= limit {
		return items, "", nil
	}
	last := items[limit-1]
	return items[:limit], platformpg.EncodeCursor(last.CreatedAt, last.ID), nil
}
