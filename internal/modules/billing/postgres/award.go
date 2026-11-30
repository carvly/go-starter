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

// AwardRepository 实现 domain.AwardRepository。
type AwardRepository struct {
	handle *dbtx.Handle
}

func NewAwardRepository(handle *dbtx.Handle) *AwardRepository {
	return &AwardRepository{handle: handle}
}

const awardColumns = `id, user_id, source, source_ref, product_id, quantity, duration, tier_group, coalesce(staff_id::text, ''), reason,
	revoked_at, coalesce(revoked_by::text, ''), revoke_reason, created_at`

func scanAward(row pgx.CollectableRow) (*domain.Award, error) {
	var v domain.Award
	err := row.Scan(&v.ID, &v.UserID, &v.Source, &v.SourceRef, &v.ProductID, &v.Quantity, &v.Duration, &v.TierGroup, &v.StaffID, &v.Reason,
		&v.RevokedAt, &v.RevokedBy, &v.RevokeReason, &v.CreatedAt)
	return &v, err
}

func (r *AwardRepository) CreateAward(ctx context.Context, v *domain.Award) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO awards (id, user_id, source, source_ref, product_id, quantity, duration, tier_group, staff_id, reason, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9, '')::uuid, $10, now())
		RETURNING created_at`,
		v.ID, v.UserID, v.Source, v.SourceRef, v.ProductID, v.Quantity, v.Duration, v.TierGroup, v.StaffID, v.Reason).Scan(&v.CreatedAt)
	if platformpg.UniqueViolation(err) == "uk_awards_user_id_tier_group" {
		return domain.ErrTrialUsed
	}
	if err != nil {
		return fmt.Errorf("postgres: create award: %w", err)
	}
	return nil
}

func (r *AwardRepository) one(ctx context.Context, query string, args ...any) (*domain.Award, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+awardColumns+` FROM awards `+query, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: get award: %w", err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanAward)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrAwardNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: get award: %w", err)
	}
	return v, nil
}

func (r *AwardRepository) GetAward(ctx context.Context, id string) (*domain.Award, error) {
	return r.one(ctx, `WHERE id = $1`, id)
}

func (r *AwardRepository) LockAward(ctx context.Context, id string) (*domain.Award, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	return r.one(ctx, `WHERE id = $1 FOR UPDATE`, id)
}

func (r *AwardRepository) RevokeAward(ctx context.Context, id string, at time.Time, staffID, reason string) error {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE awards SET revoked_at = $2, revoked_by = NULLIF($3, '')::uuid, revoke_reason = $4 WHERE id = $1`,
		id, at, staffID, reason)
	if err != nil {
		return fmt.Errorf("postgres: revoke award: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrAwardNotFound
	}
	return nil
}

func (r *AwardRepository) TrialGroups(ctx context.Context, userID string) ([]string, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT tier_group FROM awards WHERE user_id = $1 AND source = 'trial' ORDER BY tier_group`, userID)
	if err != nil {
		return nil, fmt.Errorf("postgres: trial groups: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("postgres: trial groups: %w", err)
	}
	return out, nil
}

func (r *AwardRepository) PageAwardsByUser(ctx context.Context, userID, cursor string, limit int) ([]*domain.Award, string, error) {
	limit = pageLimit(limit)
	createdAt, id, hasCursor, err := platformpg.DecodeCursor(cursor)
	if err != nil {
		return nil, "", domain.ErrInvalidCursor
	}
	q := r.handle.Resolve(ctx)
	var rows pgx.Rows
	if hasCursor {
		rows, err = q.Query(ctx, `SELECT `+awardColumns+` FROM awards WHERE user_id = $1 AND (created_at, id) < ($2, $3)
			ORDER BY created_at DESC, id DESC LIMIT $4`, userID, createdAt, id, limit+1)
	} else {
		rows, err = q.Query(ctx, `SELECT `+awardColumns+` FROM awards WHERE user_id = $1
			ORDER BY created_at DESC, id DESC LIMIT $2`, userID, limit+1)
	}
	if err != nil {
		return nil, "", fmt.Errorf("postgres: page awards: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanAward)
	if err != nil {
		return nil, "", fmt.Errorf("postgres: page awards: %w", err)
	}
	if len(items) <= limit {
		return items, "", nil
	}
	last := items[limit-1]
	return items[:limit], platformpg.EncodeCursor(last.CreatedAt, last.ID), nil
}
