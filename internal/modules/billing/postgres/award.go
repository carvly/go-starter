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

// AwardRepository 实现 domain.AwardRepository。
type AwardRepository struct {
	handle *dbtx.Handle
}

func NewAwardRepository(handle *dbtx.Handle) *AwardRepository {
	return &AwardRepository{handle: handle}
}

const awardColumns = `id, user_id, source, source_ref, level, duration, coalesce(staff_id::text, ''), reason, idempotency_key,
	revoked_at, coalesce(revoked_by::text, ''), revoke_reason, created_at`

func scanAward(row pgx.CollectableRow) (*domain.Award, error) {
	var v domain.Award
	err := row.Scan(&v.ID, &v.UserID, &v.Source, &v.SourceRef, &v.Level, &v.Duration, &v.StaffID, &v.Reason, &v.IdempotencyKey,
		&v.RevokedAt, &v.RevokedBy, &v.RevokeReason, &v.CreatedAt)
	return &v, err
}

func (r *AwardRepository) CreateAward(ctx context.Context, v *domain.Award) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO awards (id, user_id, source, source_ref, level, duration, staff_id, reason, idempotency_key, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, '')::uuid, $8, $9, now())
		RETURNING created_at`,
		v.ID, v.UserID, v.Source, v.SourceRef, v.Level, v.Duration, v.StaffID, v.Reason, v.IdempotencyKey).Scan(&v.CreatedAt)
	switch platformpg.UniqueViolation(err) {
	case "uk_awards_user_id_trial":
		return domain.ErrTrialUsed
	case "uk_awards_staff_id_idempotency_key":
		return domain.ErrAwardKeyTaken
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

func (r *AwardRepository) TrialClaimed(ctx context.Context, userID string) (bool, error) {
	var ok bool
	err := r.handle.Resolve(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM awards WHERE user_id = $1 AND source = 'trial')`, userID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("postgres: trial claimed: %w", err)
	}
	return ok, nil
}

func (r *AwardRepository) TrialClaims(ctx context.Context) (int64, error) {
	var n int64
	if err := r.handle.Resolve(ctx).QueryRow(ctx, `SELECT count(*) FROM awards WHERE source = 'trial'`).Scan(&n); err != nil {
		return 0, fmt.Errorf("postgres: trial claims: %w", err)
	}
	return n, nil
}

func (r *AwardRepository) PageAwardsByUser(ctx context.Context, userID string, p page.Request) (page.Result[*domain.Award], error) {
	var w platformpg.Where
	w.Eq("user_id", userID)
	return platformpg.ListPage(ctx, r.handle.Resolve(ctx), "awards", awardColumns, w, page.Sort{Field: "created_at", Desc: true}, p, scanAward)
}

func (r *AwardRepository) AwardByKey(ctx context.Context, staffID, key string) (*domain.Award, error) {
	if staffID == "" {
		return r.one(ctx, `WHERE staff_id IS NULL AND idempotency_key = $1`, key)
	}
	return r.one(ctx, `WHERE staff_id = $1 AND idempotency_key = $2`, staffID, key)
}
