package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/dbtx"
)

type ReclaimRepository struct {
	handle *dbtx.Handle
}

func NewReclaimRepository(handle *dbtx.Handle) *ReclaimRepository {
	return &ReclaimRepository{handle: handle}
}

func (r *ReclaimRepository) CreateReclaimLog(ctx context.Context, v *domain.ReclaimLog) error {
	items, err := json.Marshal(v.Items)
	if err != nil {
		return fmt.Errorf("postgres: encode reclaim log: %w", err)
	}
	err = r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO reclaim_logs (id, user_id, source_type, source_id, cause_type, cause_id, items, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now()) RETURNING created_at`,
		v.ID, v.UserID, v.SourceType, v.SourceID, v.CauseType, v.CauseID, items).Scan(&v.CreatedAt)
	if err != nil {
		return fmt.Errorf("postgres: create reclaim log: %w", err)
	}
	return nil
}

func scanReclaimLog(row pgx.CollectableRow) (*domain.ReclaimLog, error) {
	var v domain.ReclaimLog
	var items []byte
	if err := row.Scan(&v.ID, &v.UserID, &v.SourceType, &v.SourceID, &v.CauseType, &v.CauseID, &items, &v.CreatedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(items, &v.Items); err != nil {
		return nil, fmt.Errorf("postgres: decode reclaim log %s: %w", v.ID, err)
	}
	return &v, nil
}

const reclaimLogColumns = `id, user_id, source_type, source_id, cause_type, cause_id, items, created_at`

func (r *ReclaimRepository) list(ctx context.Context, where string, args ...any) ([]*domain.ReclaimLog, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+reclaimLogColumns+` FROM reclaim_logs WHERE `+where+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: list reclaim logs: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanReclaimLog)
	if err != nil {
		return nil, fmt.Errorf("postgres: list reclaim logs: %w", err)
	}
	return items, nil
}

func (r *ReclaimRepository) ReclaimLogsBySource(ctx context.Context, sourceType domain.SourceType, sourceID string) ([]*domain.ReclaimLog, error) {
	return r.list(ctx, `source_type = $1 AND source_id = $2`, sourceType, sourceID)
}

func (r *ReclaimRepository) ReclaimLogsByCause(ctx context.Context, causeType, causeID string) ([]*domain.ReclaimLog, error) {
	return r.list(ctx, `cause_type = $1 AND cause_id = $2`, causeType, causeID)
}

func (r *ReclaimRepository) ReclaimLogsByUser(ctx context.Context, userID string) ([]*domain.ReclaimLog, error) {
	return r.list(ctx, `user_id = $1`, userID)
}
