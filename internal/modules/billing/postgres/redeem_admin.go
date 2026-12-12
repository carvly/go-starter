package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
	platformpg "app.local/internal/platform/postgres"
)

func scanRedeemBatch(row pgx.CollectableRow) (*domain.RedeemBatch, error) {
	var v domain.RedeemBatch
	err := row.Scan(&v.ID, &v.Name, &v.Purpose, &v.Level, &v.Duration, &v.CodeCount, &v.OncePerUser, &v.StartsAt, &v.ExpiresAt,
		&v.SettlePriceCents, &v.Status, &v.CreatedBy, &v.IdempotencyKey, &v.VoidedBy, &v.VoidReason, &v.CreatedAt)
	return &v, err
}

func (r *RedeemRepository) batch(ctx context.Context, where string, args ...any) (*domain.RedeemBatch, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+redeemBatchColumns+` FROM redeem_batches `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: get redeem batch: %w", err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanRedeemBatch)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrRedeemBatchNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: get redeem batch: %w", err)
	}
	return v, nil
}

func (r *RedeemRepository) RedeemBatchByKey(ctx context.Context, staffID, key string) (*domain.RedeemBatch, error) {
	return r.batch(ctx, `WHERE created_by = $1 AND idempotency_key = $2`, staffID, key)
}

const redeemBatchDetailColumns = redeemBatchColumns + `,
	(SELECT count(*) FROM redeem_codes WHERE batch_id = redeem_batches.id AND award_id IS NOT NULL),
	(SELECT count(*) FROM redeem_codes WHERE batch_id = redeem_batches.id AND status = 'voided'),
	(SELECT count(*) FROM redeem_codes WHERE batch_id = redeem_batches.id AND status = 'unused'),
	(SELECT count(*) FROM redeem_codes c JOIN awards a ON a.id = c.award_id WHERE c.batch_id = redeem_batches.id AND a.revoked_at IS NOT NULL)`

func scanRedeemBatchDetail(row pgx.CollectableRow) (*domain.RedeemBatchDetail, error) {
	v := &domain.RedeemBatchDetail{Batch: new(domain.RedeemBatch)}
	b := v.Batch
	err := row.Scan(&b.ID, &b.Name, &b.Purpose, &b.Level, &b.Duration, &b.CodeCount, &b.OncePerUser, &b.StartsAt, &b.ExpiresAt,
		&b.SettlePriceCents, &b.Status, &b.CreatedBy, &b.IdempotencyKey, &b.VoidedBy, &b.VoidReason, &b.CreatedAt,
		&v.Stats.Redeemed, &v.Stats.Voided, &v.Stats.Unused, &v.Stats.Revoked)
	return v, err
}

func (r *RedeemRepository) ListRedeemBatches(ctx context.Context, f domain.RedeemBatchFilter, p page.Request) (page.Result[*domain.RedeemBatchDetail], error) {
	var w platformpg.Where
	w.In("status", enumStrings(f.Status))
	return platformpg.ListPage(ctx, r.handle.Resolve(ctx), "redeem_batches", redeemBatchDetailColumns, w, page.Sort{Field: "created_at", Desc: true}, p, scanRedeemBatchDetail)
}

func (r *RedeemRepository) RedeemBatchDetail(ctx context.Context, id string) (*domain.RedeemBatchDetail, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+redeemBatchDetailColumns+` FROM redeem_batches WHERE id = $1`, id)
	if err != nil {
		return nil, fmt.Errorf("postgres: get redeem batch detail: %w", err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanRedeemBatchDetail)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrRedeemBatchNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: get redeem batch detail: %w", err)
	}
	return v, nil
}

func (r *RedeemRepository) ActiveRedeemBatches(ctx context.Context) ([]*domain.RedeemBatch, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+redeemBatchColumns+` FROM redeem_batches WHERE status = 'active' ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("postgres: active redeem batches: %w", err)
	}
	v, err := pgx.CollectRows(rows, scanRedeemBatch)
	if err != nil {
		return nil, fmt.Errorf("postgres: active redeem batches: %w", err)
	}
	return v, nil
}
