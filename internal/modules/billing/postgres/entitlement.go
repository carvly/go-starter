package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/dbtx"
)

type EntitlementRepository struct {
	handle *dbtx.Handle
}

func NewEntitlementRepository(handle *dbtx.Handle) *EntitlementRepository {
	return &EntitlementRepository{handle: handle}
}

func (r *EntitlementRepository) InsertSegment(ctx context.Context, v *domain.Segment) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO entitlement_segments (id, user_id, type, name, level, source_type, source_id, product_id, card_id, starts_at, ends_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9, '')::uuid, $10, $11, now()) RETURNING created_at`,
		v.ID, v.UserID, v.Type, v.Name, v.Level, v.SourceType, v.SourceID, v.ProductID, v.CardID, v.StartsAt, v.EndsAt).Scan(&v.CreatedAt)
	if err != nil {
		return fmt.Errorf("postgres: insert entitlement segment: %w", err)
	}
	return nil
}

// LockUser 用事务级 advisory lock：要排队的是"往链上接新的时段"，行锁锁不住还不存在的行。
func (r *EntitlementRepository) LockUser(ctx context.Context, userID string) error {
	if err := requireTx(ctx, r.handle); err != nil {
		return err
	}
	if _, err := r.handle.Resolve(ctx).Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "billing:entitlements:"+userID); err != nil {
		return fmt.Errorf("postgres: lock user entitlements: %w", err)
	}
	return nil
}

const segmentColumns = `id, user_id, type, name, level, source_type, source_id, product_id, coalesce(card_id::text, ''), starts_at, ends_at, created_at`

func (r *EntitlementRepository) segments(ctx context.Context, query string, args ...any) ([]*domain.Segment, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: list entitlement segments: %w", err)
	}
	v, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*domain.Segment, error) {
		var v domain.Segment
		err := row.Scan(&v.ID, &v.UserID, &v.Type, &v.Name, &v.Level, &v.SourceType, &v.SourceID, &v.ProductID, &v.CardID, &v.StartsAt, &v.EndsAt, &v.CreatedAt)
		return &v, err
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: list entitlement segments: %w", err)
	}
	return v, nil
}

func (r *EntitlementRepository) Segments(ctx context.Context, userID, typ, name string) ([]*domain.Segment, error) {
	return r.segments(ctx, `SELECT `+segmentColumns+` FROM entitlement_segments
		WHERE user_id = $1 AND type = $2 AND name = $3 ORDER BY starts_at, id`, userID, typ, name)
}

func (r *EntitlementRepository) SegmentsBySource(ctx context.Context, sourceType domain.SourceType, sourceID string) ([]*domain.Segment, error) {
	return r.segments(ctx, `SELECT `+segmentColumns+` FROM entitlement_segments
		WHERE source_id = $2 AND source_type = $1 ORDER BY starts_at, id`, sourceType, sourceID)
}

func (r *EntitlementRepository) OwnedProducts(ctx context.Context, userID string, at time.Time) ([]string, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT DISTINCT product_id::text FROM entitlement_segments WHERE user_id = $1 AND (ends_at IS NULL OR ends_at > $2) ORDER BY 1`, userID, at)
	if err != nil {
		return nil, fmt.Errorf("postgres: owned products: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("postgres: owned products: %w", err)
	}
	return ids, nil
}

func (r *EntitlementRepository) PendingSegments(ctx context.Context, userID string, at time.Time) ([]*domain.Segment, error) {
	return r.segments(ctx, `SELECT `+segmentColumns+` FROM entitlement_segments
		WHERE user_id = $1 AND starts_at > $2 ORDER BY starts_at, id`, userID, at)
}

func (r *EntitlementRepository) EndSegment(ctx context.Context, id string, endsAt time.Time) error {
	if _, err := r.handle.Resolve(ctx).Exec(ctx, `UPDATE entitlement_segments SET ends_at = $2 WHERE id = $1`, id, endsAt); err != nil {
		return fmt.Errorf("postgres: end entitlement segment: %w", err)
	}
	return nil
}

func (r *EntitlementRepository) DeleteSegment(ctx context.Context, id string) error {
	if _, err := r.handle.Resolve(ctx).Exec(ctx, `DELETE FROM entitlement_segments WHERE id = $1`, id); err != nil {
		return fmt.Errorf("postgres: delete entitlement segment: %w", err)
	}
	return nil
}

const stateColumns = `user_id, type, name, level, valid_until, version, updated_at`

func scanState(row pgx.CollectableRow) (*domain.EntitlementState, error) {
	var v domain.EntitlementState
	err := row.Scan(&v.UserID, &v.Type, &v.Name, &v.Level, &v.ValidUntil, &v.Version, &v.UpdatedAt)
	return &v, err
}

func (r *EntitlementRepository) LockState(ctx context.Context, userID, typ, name string) (*domain.EntitlementState, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	q := r.handle.Resolve(ctx)
	if _, err := q.Exec(ctx, `
		INSERT INTO entitlement_states (user_id, type, name, created_at, updated_at) VALUES ($1, $2, $3, now(), now())
		ON CONFLICT (user_id, type, name) DO NOTHING`, userID, typ, name); err != nil {
		return nil, fmt.Errorf("postgres: lock entitlement state: %w", err)
	}
	rows, err := q.Query(ctx, `SELECT `+stateColumns+` FROM entitlement_states WHERE user_id = $1 AND type = $2 AND name = $3 FOR UPDATE`,
		userID, typ, name)
	if err != nil {
		return nil, fmt.Errorf("postgres: lock entitlement state: %w", err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanState)
	if err != nil {
		return nil, fmt.Errorf("postgres: lock entitlement state: %w", err)
	}
	return v, nil
}

func (r *EntitlementRepository) SaveState(ctx context.Context, v *domain.EntitlementState) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		UPDATE entitlement_states SET level = $4, valid_until = $5, version = $6, updated_at = now()
		WHERE user_id = $1 AND type = $2 AND name = $3 RETURNING updated_at`,
		v.UserID, v.Type, v.Name, v.Level, v.ValidUntil, v.Version).Scan(&v.UpdatedAt)
	if err != nil {
		return fmt.Errorf("postgres: save entitlement state: %w", err)
	}
	return nil
}

func (r *EntitlementRepository) States(ctx context.Context, userID string) ([]*domain.EntitlementState, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+stateColumns+` FROM entitlement_states WHERE user_id = $1 ORDER BY type, name`, userID)
	if err != nil {
		return nil, fmt.Errorf("postgres: list entitlement states: %w", err)
	}
	v, err := pgx.CollectRows(rows, scanState)
	if err != nil {
		return nil, fmt.Errorf("postgres: list entitlement states: %w", err)
	}
	return v, nil
}

func (r *EntitlementRepository) DueStates(ctx context.Context, now time.Time, limit int) ([]*domain.EntitlementState, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT `+stateColumns+` FROM entitlement_states WHERE valid_until <= $1 ORDER BY valid_until, user_id, type, name LIMIT $2`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: due entitlement states: %w", err)
	}
	v, err := pgx.CollectRows(rows, scanState)
	if err != nil {
		return nil, fmt.Errorf("postgres: due entitlement states: %w", err)
	}
	return v, nil
}
