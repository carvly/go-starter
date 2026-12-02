package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/dbtx"
	platformpg "app.local/internal/platform/postgres"
)

type SubscriptionRepository struct{ handle *dbtx.Handle }

func NewSubscriptionRepository(handle *dbtx.Handle) *SubscriptionRepository {
	return &SubscriptionRepository{handle: handle}
}

func (r *SubscriptionRepository) SyncFailureCount(ctx context.Context) (int, error) {
	var count int
	if err := r.handle.Resolve(ctx).QueryRow(ctx, `SELECT count(*) FROM subscriptions WHERE deleted_at IS NULL AND sync_error <> ''`).Scan(&count); err != nil {
		return 0, fmt.Errorf("postgres: count subscription sync failures: %w", err)
	}
	return count, nil
}

func subscriptionFilterValue(v string) any {
	if v == "" {
		return nil
	}
	return v
}

const subscriptionColumns = `id, user_id, product_id, tier_group, channel, channel_app, channel_ref, channel_group, history_revision,
	status, auto_renew, ownership, sandbox, current_transaction_id, current_period_start, current_period_end, grace_until,
	coalesce(pending_product_id::text, ''), observed_at, channel_revoked_at, next_sync_at, synced_at, sync_error, ended_at, deleted_at,
	created_at, updated_at`

func scanSubscription(row pgx.CollectableRow) (*domain.Subscription, error) {
	var v domain.Subscription
	err := row.Scan(&v.ID, &v.UserID, &v.ProductID, &v.TierGroup, &v.Channel, &v.ChannelApp, &v.ChannelRef, &v.ChannelGroup,
		&v.HistoryRevision, &v.Status, &v.AutoRenew, &v.Ownership, &v.Sandbox, &v.CurrentTransactionID, &v.CurrentPeriodStart,
		&v.CurrentPeriodEnd, &v.GraceUntil, &v.PendingProductID, &v.ObservedAt, &v.ChannelRevokedAt, &v.NextSyncAt, &v.SyncedAt,
		&v.SyncError, &v.EndedAt, &v.DeletedAt, &v.CreatedAt, &v.UpdatedAt)
	return &v, err
}

func (r *SubscriptionRepository) CreateSubscription(ctx context.Context, v *domain.Subscription) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO subscriptions (id, user_id, product_id, tier_group, channel, channel_app, channel_ref, channel_group,
			history_revision, status, auto_renew, ownership, sandbox, current_transaction_id, current_period_start, current_period_end,
			grace_until, pending_product_id, observed_at, channel_revoked_at, next_sync_at, synced_at, sync_error, ended_at, deleted_at,
			created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17,
			NULLIF($18, '')::uuid, $19, $20, $21, $22, $23, $24, $25, now(), now())
		RETURNING created_at, updated_at`,
		v.ID, v.UserID, v.ProductID, v.TierGroup, v.Channel, v.ChannelApp, v.ChannelRef, v.ChannelGroup, v.HistoryRevision,
		v.Status, v.AutoRenew, v.Ownership, v.Sandbox, v.CurrentTransactionID, v.CurrentPeriodStart, v.CurrentPeriodEnd,
		v.GraceUntil, v.PendingProductID, v.ObservedAt, v.ChannelRevokedAt, v.NextSyncAt, v.SyncedAt, v.SyncError, v.EndedAt, v.DeletedAt,
	).Scan(&v.CreatedAt, &v.UpdatedAt)
	if platformpg.UniqueViolation(err) == "uk_subscriptions_channel_channel_app_channel_ref" {
		return domain.ErrSubscriptionTaken
	}
	if err != nil {
		return fmt.Errorf("postgres: create subscription: %w", err)
	}
	return nil
}

func (r *SubscriptionRepository) one(ctx context.Context, query string, args ...any) (*domain.Subscription, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions `+query, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: get subscription: %w", err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanSubscription)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrSubscriptionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: get subscription: %w", err)
	}
	return v, nil
}

func (r *SubscriptionRepository) GetSubscription(ctx context.Context, id string) (*domain.Subscription, error) {
	return r.one(ctx, `WHERE id = $1`, id)
}

func (r *SubscriptionRepository) LockSubscription(ctx context.Context, id string) (*domain.Subscription, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	return r.one(ctx, `WHERE id = $1 FOR UPDATE`, id)
}

func (r *SubscriptionRepository) SubscriptionByChannelRef(ctx context.Context, channel, app, ref string) (*domain.Subscription, error) {
	return r.one(ctx, `WHERE channel = $1 AND channel_app = $2 AND channel_ref = $3`, channel, app, ref)
}

func (r *SubscriptionRepository) LockSubscriptionByChannelRef(ctx context.Context, channel, app, ref string) (*domain.Subscription, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	return r.one(ctx, `WHERE channel = $1 AND channel_app = $2 AND channel_ref = $3 FOR UPDATE`, channel, app, ref)
}

func (r *SubscriptionRepository) SaveSubscription(ctx context.Context, v *domain.Subscription) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		UPDATE subscriptions SET user_id = $2, product_id = $3, tier_group = $4, channel_group = $5, history_revision = $6,
			status = $7, auto_renew = $8, ownership = $9, sandbox = $10, current_transaction_id = $11,
			current_period_start = $12, current_period_end = $13, grace_until = $14, pending_product_id = NULLIF($15, '')::uuid,
			observed_at = $16, channel_revoked_at = $17, next_sync_at = $18, synced_at = $19, sync_error = $20,
			ended_at = $21, deleted_at = $22, updated_at = now()
		WHERE id = $1 RETURNING updated_at`,
		v.ID, v.UserID, v.ProductID, v.TierGroup, v.ChannelGroup, v.HistoryRevision, v.Status, v.AutoRenew, v.Ownership,
		v.Sandbox, v.CurrentTransactionID, v.CurrentPeriodStart, v.CurrentPeriodEnd, v.GraceUntil, v.PendingProductID,
		v.ObservedAt, v.ChannelRevokedAt, v.NextSyncAt, v.SyncedAt, v.SyncError, v.EndedAt, v.DeletedAt,
	).Scan(&v.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrSubscriptionNotFound
	}
	if err != nil {
		return fmt.Errorf("postgres: save subscription: %w", err)
	}
	return nil
}

func (r *SubscriptionRepository) PageSubscriptionsByUser(ctx context.Context, userID, cursor string, limit int) ([]*domain.Subscription, string, error) {
	limit = pageLimit(limit)
	createdAt, id, hasCursor, err := platformpg.DecodeCursor(cursor)
	if err != nil {
		return nil, "", domain.ErrInvalidCursor
	}
	q := r.handle.Resolve(ctx)
	var rows pgx.Rows
	if hasCursor {
		rows, err = q.Query(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions WHERE user_id = $1 AND (created_at, id) < ($2, $3)
			ORDER BY created_at DESC, id DESC LIMIT $4`, userID, createdAt, id, limit+1)
	} else {
		rows, err = q.Query(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions WHERE user_id = $1
			ORDER BY created_at DESC, id DESC LIMIT $2`, userID, limit+1)
	}
	if err != nil {
		return nil, "", fmt.Errorf("postgres: page subscriptions: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanSubscription)
	if err != nil {
		return nil, "", fmt.Errorf("postgres: page subscriptions: %w", err)
	}
	if len(items) <= limit {
		return items, "", nil
	}
	last := items[limit-1]
	return items[:limit], platformpg.EncodeCursor(last.CreatedAt, last.ID), nil
}

func (r *SubscriptionRepository) SubscriptionsByUser(ctx context.Context, userID string) ([]*domain.Subscription, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions WHERE user_id = $1 ORDER BY id`, userID)
	if err != nil {
		return nil, fmt.Errorf("postgres: list user subscriptions: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanSubscription)
	if err != nil {
		return nil, fmt.Errorf("postgres: list user subscriptions: %w", err)
	}
	return items, nil
}

func (r *SubscriptionRepository) DueSubscriptions(ctx context.Context, now time.Time, limit int) ([]string, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT id FROM subscriptions
		WHERE deleted_at IS NULL AND next_sync_at IS NOT NULL AND next_sync_at <= $1 ORDER BY next_sync_at, id LIMIT $2`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: due subscriptions: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("postgres: due subscriptions: %w", err)
	}
	return ids, nil
}

func (r *SubscriptionRepository) ListSubscriptions(ctx context.Context, f domain.SubscriptionFilter, p page.Request) (page.Result[*domain.Subscription], error) {
	var w platformpg.Where
	w.Eq("user_id", subscriptionFilterValue(f.UserID))
	w.Eq("channel", subscriptionFilterValue(f.Channel))
	if f.AutoRenew != nil {
		w.Eq("auto_renew", *f.AutoRenew)
	}
	status := make([]string, len(f.Status))
	for i, v := range f.Status {
		status[i] = string(v)
	}
	w.In("status", status)
	w.Range("current_period_end", f.ExpiresAtFrom, f.ExpiresAtTo)
	return platformpg.ListPage(ctx, r.handle.Resolve(ctx), "subscriptions", subscriptionColumns, w,
		page.Sort{Field: "created_at", Desc: true}, p, scanSubscription)
}

func (r *SubscriptionRepository) RecordRevocation(ctx context.Context, v *domain.StoreRevocation) (bool, error) {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		INSERT INTO subscription_revocations (id, order_id, user_id, channel, transaction_id, observed_at, revoked_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now(), now())
		ON CONFLICT (channel, transaction_id) DO UPDATE SET observed_at = EXCLUDED.observed_at, revoked_at = EXCLUDED.revoked_at, updated_at = now()
		WHERE subscription_revocations.observed_at < EXCLUDED.observed_at`,
		v.ID, v.OrderID, v.UserID, v.Channel, v.TransactionID, v.ObservedAt, v.RevokedAt)
	if err != nil {
		return false, fmt.Errorf("postgres: record subscription revocation: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (r *SubscriptionRepository) RevocationsBySubscription(ctx context.Context, subscriptionID string) ([]*domain.StoreRevocation, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT sr.id, sr.order_id, sr.user_id, sr.channel, sr.transaction_id, sr.observed_at, sr.revoked_at, sr.created_at, sr.updated_at
		FROM subscription_revocations sr JOIN orders o ON o.id = sr.order_id
		WHERE o.subscription_id = $1 ORDER BY sr.observed_at, sr.id`, subscriptionID)
	if err != nil {
		return nil, fmt.Errorf("postgres: list subscription revocations: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*domain.StoreRevocation, error) {
		var v domain.StoreRevocation
		err := row.Scan(&v.ID, &v.OrderID, &v.UserID, &v.Channel, &v.TransactionID, &v.ObservedAt, &v.RevokedAt, &v.CreatedAt, &v.UpdatedAt)
		return &v, err
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: list subscription revocations: %w", err)
	}
	return items, nil
}
