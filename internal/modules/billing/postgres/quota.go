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

type QuotaRepository struct {
	handle *dbtx.Handle
}

func NewQuotaRepository(handle *dbtx.Handle) *QuotaRepository {
	return &QuotaRepository{handle: handle}
}

// LockAccount 用事务级 advisory lock 锁 (用户, 额度 key)：桶会在锁住期间新增，行锁锁不住还不存在的行。
func (r *QuotaRepository) LockAccount(ctx context.Context, userID, key string) error {
	if err := requireTx(ctx, r.handle); err != nil {
		return err
	}
	if _, err := r.handle.Resolve(ctx).Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "billing:quota:"+userID+":"+key); err != nil {
		return fmt.Errorf("postgres: lock quota account: %w", err)
	}
	return nil
}

const allowanceColumns = `id, user_id, key, amount, per, source_type, source_id, coalesce(card_id::text, ''), anchor_at, issued, next_at, ends_at,
	suspended, created_at, updated_at`

func scanAllowance(row pgx.CollectableRow) (*domain.Allowance, error) {
	var v domain.Allowance
	var issued int64
	err := row.Scan(&v.ID, &v.UserID, &v.Key, &v.Amount, &v.Per, &v.SourceType, &v.SourceID, &v.CardID, &v.AnchorAt, &issued, &v.NextAt, &v.EndsAt,
		&v.Suspended, &v.CreatedAt, &v.UpdatedAt)
	v.Issued = int(issued)
	return &v, err
}

func (r *QuotaRepository) CreateAllowance(ctx context.Context, v *domain.Allowance) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO quota_allowances (id, user_id, key, amount, per, source_type, source_id, card_id, anchor_at, issued, next_at, ends_at, suspended,
			created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, '')::uuid, $9, $10, $11, $12, $13, now(), now()) RETURNING created_at, updated_at`,
		v.ID, v.UserID, v.Key, v.Amount, v.Per, v.SourceType, v.SourceID, v.CardID, v.AnchorAt, v.Issued, v.NextAt, v.EndsAt, v.Suspended,
	).Scan(&v.CreatedAt, &v.UpdatedAt)
	if err != nil {
		return fmt.Errorf("postgres: create quota allowance: %w", err)
	}
	return nil
}

func (r *QuotaRepository) allowance(ctx context.Context, query string, args ...any) (*domain.Allowance, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, query, args...)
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

func (r *QuotaRepository) LockAllowance(ctx context.Context, id string) (*domain.Allowance, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	return r.allowance(ctx, `SELECT `+allowanceColumns+` FROM quota_allowances WHERE id = $1 FOR UPDATE`, id)
}

func (r *QuotaRepository) SaveAllowance(ctx context.Context, v *domain.Allowance) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		UPDATE quota_allowances SET amount = $2, per = $3, anchor_at = $4, issued = $5, next_at = $6, ends_at = $7, suspended = $8, updated_at = now()
		WHERE id = $1 RETURNING updated_at`, v.ID, v.Amount, v.Per, v.AnchorAt, v.Issued, v.NextAt, v.EndsAt, v.Suspended).Scan(&v.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrAllowanceNotFound
	}
	if err != nil {
		return fmt.Errorf("postgres: save quota allowance: %w", err)
	}
	return nil
}

func (r *QuotaRepository) DueAllowances(ctx context.Context, now time.Time, limit int) ([]string, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT id FROM quota_allowances WHERE NOT suspended AND next_at <= $1 AND next_at < ends_at
		ORDER BY next_at, id LIMIT $2`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: due quota allowances: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("postgres: due quota allowances: %w", err)
	}
	return ids, nil
}

func (r *QuotaRepository) AllowancesBySource(ctx context.Context, sourceType domain.SourceType, sourceID string) ([]*domain.Allowance, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+allowanceColumns+` FROM quota_allowances
		WHERE source_type = $1 AND source_id = $2 ORDER BY id FOR UPDATE`, sourceType, sourceID)
	if err != nil {
		return nil, fmt.Errorf("postgres: list quota allowances: %w", err)
	}
	v, err := pgx.CollectRows(rows, scanAllowance)
	if err != nil {
		return nil, fmt.Errorf("postgres: list quota allowances: %w", err)
	}
	return v, nil
}

func (r *QuotaRepository) DeleteAllowance(ctx context.Context, id string) error {
	if _, err := r.handle.Resolve(ctx).Exec(ctx, `DELETE FROM quota_allowances WHERE id = $1`, id); err != nil {
		return fmt.Errorf("postgres: delete quota allowance: %w", err)
	}
	return nil
}

const bucketColumns = `id, user_id, key, kind, source_type, source_id, period_start, granted, remaining, starts_at, expires_at, frozen_at, revoked_at,
	coalesce(refund_id::text, ''), created_at`

func scanBucket(row pgx.CollectableRow) (*domain.Bucket, error) {
	var v domain.Bucket
	err := row.Scan(&v.ID, &v.UserID, &v.Key, &v.Kind, &v.SourceType, &v.SourceID, &v.PeriodStart, &v.Granted, &v.Remaining,
		&v.StartsAt, &v.ExpiresAt, &v.FrozenAt, &v.RevokedAt, &v.RefundID, &v.CreatedAt)
	return &v, err
}

func (r *QuotaRepository) InsertBucket(ctx context.Context, v *domain.Bucket) (bool, error) {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO quota_buckets (id, user_id, key, kind, source_type, source_id, period_start, granted, remaining, starts_at,
			expires_at, frozen_at, revoked_at, refund_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, NULLIF($14, '')::uuid, now(), now())
		ON CONFLICT (source_id, period_start) WHERE period_start IS NOT NULL DO NOTHING
		RETURNING created_at`,
		v.ID, v.UserID, v.Key, v.Kind, v.SourceType, v.SourceID, v.PeriodStart, v.Granted, v.Remaining, v.StartsAt,
		v.ExpiresAt, v.FrozenAt, v.RevokedAt, v.RefundID).Scan(&v.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("postgres: insert quota bucket: %w", err)
	}
	return true, nil
}

func (r *QuotaRepository) buckets(ctx context.Context, query string, args ...any) ([]*domain.Bucket, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: list quota buckets: %w", err)
	}
	v, err := pgx.CollectRows(rows, scanBucket)
	if err != nil {
		return nil, fmt.Errorf("postgres: list quota buckets: %w", err)
	}
	return v, nil
}

func (r *QuotaRepository) UsableBuckets(ctx context.Context, userID, key string, at time.Time) ([]*domain.Bucket, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	return r.buckets(ctx, `
		SELECT `+bucketColumns+` FROM quota_buckets
		WHERE user_id = $1 AND key = $2 AND remaining > 0 AND revoked_at IS NULL
			AND starts_at <= $3 AND (expires_at IS NULL OR $3 < expires_at) AND (frozen_at IS NULL OR $3 < frozen_at)
		ORDER BY id FOR UPDATE`, userID, key, at)
}

func (r *QuotaRepository) SetBucketRemaining(ctx context.Context, id string, remaining int64) error {
	if _, err := r.handle.Resolve(ctx).Exec(ctx, `UPDATE quota_buckets SET remaining = $2, updated_at = now() WHERE id = $1`, id, remaining); err != nil {
		return fmt.Errorf("postgres: set bucket remaining: %w", err)
	}
	return nil
}

func (r *QuotaRepository) Buckets(ctx context.Context, userID string, now time.Time) ([]*domain.Bucket, error) {
	return r.buckets(ctx, `
		SELECT `+bucketColumns+` FROM quota_buckets
		WHERE user_id = $1 AND remaining > 0 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > $2)
		ORDER BY id`, userID, now)
}

func (r *QuotaRepository) BucketsBySources(ctx context.Context, sourceType domain.SourceType, sourceIDs []string) ([]*domain.Bucket, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	return r.buckets(ctx, `SELECT `+bucketColumns+` FROM quota_buckets
		WHERE source_id = ANY($2) AND source_type = $1 ORDER BY id FOR UPDATE`, sourceType, sourceIDs)
}

func (r *QuotaRepository) RevokeBucket(ctx context.Context, id string, at time.Time) error {
	if _, err := r.handle.Resolve(ctx).Exec(ctx, `UPDATE quota_buckets SET revoked_at = $2, updated_at = now() WHERE id = $1`, id, at); err != nil {
		return fmt.Errorf("postgres: revoke quota bucket: %w", err)
	}
	return nil
}

func (r *QuotaRepository) SaveSubscriptionBucket(ctx context.Context, v *domain.Bucket) error {
	_, err := r.handle.Resolve(ctx).Exec(ctx, `UPDATE quota_buckets SET expires_at = $2, frozen_at = $3,
		revoked_at = $4, refund_id = NULLIF($5, '')::uuid, updated_at = now() WHERE id = $1`,
		v.ID, v.ExpiresAt, v.FrozenAt, v.RevokedAt, v.RefundID)
	if err != nil {
		return fmt.Errorf("postgres: save subscription bucket: %w", err)
	}
	return nil
}

func (r *QuotaRepository) BucketsByRefund(ctx context.Context, refundID string) ([]*domain.Bucket, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	return r.buckets(ctx, `SELECT `+bucketColumns+` FROM quota_buckets WHERE refund_id = $1 ORDER BY id FOR UPDATE`, refundID)
}

func (r *QuotaRepository) InsertUsage(ctx context.Context, v *domain.Usage) (bool, error) {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO quota_usages (usage_id, user_id, key, meter, quantity, rate_id, amount, overdraft, occurred_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now())
		ON CONFLICT (usage_id) DO NOTHING RETURNING created_at`,
		v.UsageID, v.UserID, v.Key, v.Meter, v.Quantity, v.RateID, v.Amount, v.Overdraft, v.OccurredAt).Scan(&v.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("postgres: insert quota usage: %w", err)
	}
	return true, nil
}

func (r *QuotaRepository) InsertAllocations(ctx context.Context, v []domain.Allocation) error {
	q := r.handle.Resolve(ctx)
	for _, a := range v {
		if _, err := q.Exec(ctx, `INSERT INTO quota_allocations (usage_id, bucket_id, amount, created_at) VALUES ($1, $2, $3, now())`,
			a.UsageID, a.BucketID, a.Amount); err != nil {
			return fmt.Errorf("postgres: insert quota allocation: %w", err)
		}
	}
	return nil
}

func (r *QuotaRepository) InsertDebt(ctx context.Context, v *domain.Debt) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO quota_debts (usage_id, user_id, key, amount, remaining, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, now(), now()) RETURNING created_at`,
		v.UsageID, v.UserID, v.Key, v.Amount, v.Remaining).Scan(&v.CreatedAt)
	if err != nil {
		return fmt.Errorf("postgres: insert quota debt: %w", err)
	}
	return nil
}

func (r *QuotaRepository) OpenDebts(ctx context.Context, userID, key string) ([]*domain.Debt, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT usage_id, user_id, key, amount, remaining, created_at FROM quota_debts
		WHERE user_id = $1 AND key = $2 AND remaining > 0 ORDER BY created_at, usage_id FOR UPDATE`, userID, key)
	if err != nil {
		return nil, fmt.Errorf("postgres: open quota debts: %w", err)
	}
	v, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*domain.Debt, error) {
		var v domain.Debt
		err := row.Scan(&v.UsageID, &v.UserID, &v.Key, &v.Amount, &v.Remaining, &v.CreatedAt)
		return &v, err
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: open quota debts: %w", err)
	}
	return v, nil
}

func (r *QuotaRepository) SetDebtRemaining(ctx context.Context, usageID string, remaining int64) error {
	if _, err := r.handle.Resolve(ctx).Exec(ctx, `UPDATE quota_debts SET remaining = $2, updated_at = now() WHERE usage_id = $1`, usageID, remaining); err != nil {
		return fmt.Errorf("postgres: set debt remaining: %w", err)
	}
	return nil
}

func (r *QuotaRepository) DebtTotals(ctx context.Context, userID string) (map[string]int64, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT key, sum(remaining)::bigint FROM quota_debts WHERE user_id = $1 AND remaining > 0 GROUP BY key`, userID)
	if err != nil {
		return nil, fmt.Errorf("postgres: quota debt totals: %w", err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var k string
		var n int64
		if err := rows.Scan(&k, &n); err != nil {
			return nil, fmt.Errorf("postgres: quota debt totals: %w", err)
		}
		out[k] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres: quota debt totals: %w", err)
	}
	return out, nil
}

func (r *QuotaRepository) PageUsages(ctx context.Context, userID, cursor string, limit int) ([]*domain.Usage, string, error) {
	limit = pageLimit(limit)
	createdAt, id, hasCursor, err := platformpg.DecodeCursor(cursor)
	if err != nil {
		return nil, "", domain.ErrInvalidCursor
	}
	const cols = `usage_id, user_id, key, meter, quantity, rate_id, amount, overdraft, occurred_at, created_at`
	q := r.handle.Resolve(ctx)
	var rows pgx.Rows
	if hasCursor {
		rows, err = q.Query(ctx, `SELECT `+cols+` FROM quota_usages WHERE user_id = $1 AND (created_at, usage_id) < ($2, $3)
			ORDER BY created_at DESC, usage_id DESC LIMIT $4`, userID, createdAt, id, limit+1)
	} else {
		rows, err = q.Query(ctx, `SELECT `+cols+` FROM quota_usages WHERE user_id = $1
			ORDER BY created_at DESC, usage_id DESC LIMIT $2`, userID, limit+1)
	}
	if err != nil {
		return nil, "", fmt.Errorf("postgres: page quota usages: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*domain.Usage, error) {
		var v domain.Usage
		err := row.Scan(&v.UsageID, &v.UserID, &v.Key, &v.Meter, &v.Quantity, &v.RateID, &v.Amount, &v.Overdraft, &v.OccurredAt, &v.CreatedAt)
		return &v, err
	})
	if err != nil {
		return nil, "", fmt.Errorf("postgres: page quota usages: %w", err)
	}
	if len(items) <= limit {
		return items, "", nil
	}
	last := items[limit-1]
	return items[:limit], platformpg.EncodeCursor(last.CreatedAt, last.UsageID), nil
}
