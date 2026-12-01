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

// RedeemRepository 实现 domain.RedeemRepository。
type RedeemRepository struct {
	handle *dbtx.Handle
}

func NewRedeemRepository(handle *dbtx.Handle) *RedeemRepository {
	return &RedeemRepository{handle: handle}
}

const redeemBatchColumns = `id, name, purpose, product_id, quantity, code_count, once_per_user, starts_at, expires_at,
	settle_price_cents, settle_currency, status, coalesce(created_by::text, ''), idempotency_key, coalesce(voided_by::text, ''), void_reason, created_at`

const redeemCodeColumns = `code_hash, batch_id, status, coalesce(redeemed_by::text, ''), redeemed_at, coalesce(award_id::text, ''), coalesce(voided_by::text, ''), void_reason`

func scanRedeemCode(row pgx.CollectableRow) (*domain.RedeemCode, error) {
	var v domain.RedeemCode
	err := row.Scan(&v.Hash, &v.BatchID, &v.Status, &v.RedeemedBy, &v.RedeemedAt, &v.AwardID, &v.VoidedBy, &v.VoidReason)
	return &v, err
}

func (r *RedeemRepository) CreateRedeemBatch(ctx context.Context, b *domain.RedeemBatch, hashes []string) error {
	if err := requireTx(ctx, r.handle); err != nil {
		return err
	}
	q := r.handle.Resolve(ctx)
	err := q.QueryRow(ctx, `
		INSERT INTO redeem_batches (id, name, purpose, product_id, quantity, code_count, once_per_user, starts_at, expires_at,
			settle_price_cents, settle_currency, status, created_by, idempotency_key, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NULLIF($13, '')::uuid, $14, now(), now())
		RETURNING created_at`,
		b.ID, b.Name, b.Purpose, b.ProductID, b.Quantity, b.CodeCount, b.OncePerUser, b.StartsAt, b.ExpiresAt,
		b.SettlePriceCents, b.SettleCurrency, b.Status, b.CreatedBy, b.IdempotencyKey).Scan(&b.CreatedAt)
	if platformpg.UniqueViolation(err) == "uk_redeem_batches_created_by_idempotency_key" {
		return domain.ErrRedeemBatchKeyTaken
	}
	if err != nil {
		return fmt.Errorf("postgres: create redeem batch: %w", err)
	}
	if _, err := q.Exec(ctx, `
		INSERT INTO redeem_codes (code_hash, batch_id, status, created_at, updated_at)
		SELECT h, $2, 'unused', now(), now() FROM unnest($1::text[]) AS h`, hashes, b.ID); err != nil {
		return fmt.Errorf("postgres: create redeem codes: %w", err)
	}
	return nil
}

func (r *RedeemRepository) GetRedeemBatch(ctx context.Context, id string) (*domain.RedeemBatch, error) {
	return r.batch(ctx, `WHERE id = $1`, id)
}

func (r *RedeemRepository) code(ctx context.Context, what, query string, args ...any) (*domain.RedeemCode, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: %s: %w", what, err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanRedeemCode)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrRedeemCodeInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: %s: %w", what, err)
	}
	return v, nil
}

func (r *RedeemRepository) ClaimRedeemCode(ctx context.Context, hash, userID string, at time.Time) (*domain.RedeemCode, error) {
	return r.code(ctx, "claim redeem code", `
		UPDATE redeem_codes SET status = 'redeemed', redeemed_by = $2, redeemed_at = $3, updated_at = now()
		WHERE code_hash = $1 AND status = 'unused'
		RETURNING `+redeemCodeColumns, hash, userID, at)
}

func (r *RedeemRepository) GetRedeemCode(ctx context.Context, hash string) (*domain.RedeemCode, error) {
	return r.code(ctx, "get redeem code", `SELECT `+redeemCodeColumns+` FROM redeem_codes WHERE code_hash = $1`, hash)
}

func (r *RedeemRepository) InsertRedeemClaim(ctx context.Context, batchID, userID string) (bool, error) {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		INSERT INTO redeem_claims (batch_id, user_id, created_at) VALUES ($1, $2, now()) ON CONFLICT DO NOTHING`, batchID, userID)
	if err != nil {
		return false, fmt.Errorf("postgres: insert redeem claim: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (r *RedeemRepository) SetRedeemCodeAward(ctx context.Context, hash, awardID string) error {
	if _, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE redeem_codes SET award_id = $2, updated_at = now() WHERE code_hash = $1`, hash, awardID); err != nil {
		return fmt.Errorf("postgres: set redeem code award: %w", err)
	}
	return nil
}

func (r *RedeemRepository) VoidRedeemBatch(ctx context.Context, id, staffID, reason string) error {
	if err := requireTx(ctx, r.handle); err != nil {
		return err
	}
	q := r.handle.Resolve(ctx)
	tag, err := q.Exec(ctx, `UPDATE redeem_batches SET status = 'voided', voided_by = NULLIF($2, '')::uuid, void_reason = $3, updated_at = now() WHERE id = $1`, id, staffID, reason)
	if err != nil {
		return fmt.Errorf("postgres: void redeem batch: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrRedeemBatchNotFound
	}
	if _, err := q.Exec(ctx, `
		UPDATE redeem_codes SET status = 'voided', updated_at = now() WHERE batch_id = $1 AND status = 'unused'`, id); err != nil {
		return fmt.Errorf("postgres: void redeem codes: %w", err)
	}
	return nil
}

func (r *RedeemRepository) VoidRedeemCode(ctx context.Context, hash, staffID, reason string) (*domain.RedeemCode, error) {
	// 先加锁读出作废前的状态，再改：一条 UPDATE ... RETURNING 只能拿到改后的值。
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	before, err := r.code(ctx, "lock redeem code", `SELECT `+redeemCodeColumns+` FROM redeem_codes WHERE code_hash = $1 FOR UPDATE`, hash)
	if err != nil {
		return nil, err
	}
	if _, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE redeem_codes SET status = 'voided', voided_by = NULLIF($2, '')::uuid, void_reason = $3, updated_at = now() WHERE code_hash = $1`, hash, staffID, reason); err != nil {
		return nil, fmt.Errorf("postgres: void redeem code: %w", err)
	}
	return before, nil
}

func (r *RedeemRepository) RedeemedAwards(ctx context.Context, batchID string) ([]string, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT award_id::text FROM redeem_codes WHERE batch_id = $1 AND award_id IS NOT NULL ORDER BY award_id`, batchID)
	if err != nil {
		return nil, fmt.Errorf("postgres: redeemed awards: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("postgres: redeemed awards: %w", err)
	}
	return out, nil
}
