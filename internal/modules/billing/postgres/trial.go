package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/dbtx"
	platformpg "app.local/internal/platform/postgres"
)

// TrialRepository 实现 domain.TrialRepository。
type TrialRepository struct {
	handle *dbtx.Handle
}

func NewTrialRepository(handle *dbtx.Handle) *TrialRepository {
	return &TrialRepository{handle: handle}
}

const trialColumns = `id, tier_group, product_id, duration, conditions, status, version, created_at, updated_at`

func scanTrial(row pgx.CollectableRow) (*domain.Trial, error) {
	var v domain.Trial
	err := row.Scan(&v.ID, &v.TierGroup, &v.ProductID, &v.Duration, &v.Conditions, &v.Status, &v.Version, &v.CreatedAt, &v.UpdatedAt)
	return &v, err
}

func (r *TrialRepository) CreateTrial(ctx context.Context, v *domain.Trial) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO trials (id, tier_group, product_id, duration, conditions, status, version, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now(), now())
		RETURNING created_at, updated_at`,
		v.ID, v.TierGroup, v.ProductID, v.Duration, v.Conditions, v.Status, v.Version).Scan(&v.CreatedAt, &v.UpdatedAt)
	if platformpg.UniqueViolation(err) == "uk_trials_tier_group" {
		return domain.ErrTrialGroupTaken
	}
	if err != nil {
		return fmt.Errorf("postgres: create trial: %w", err)
	}
	return nil
}

// UpdateTrial 的 UPDATE 要等进行中的领取（LockActiveTrial 的共享锁）提交后才能执行。
func (r *TrialRepository) UpdateTrial(ctx context.Context, v *domain.Trial) error {
	q := r.handle.Resolve(ctx)
	err := q.QueryRow(ctx, `
		UPDATE trials SET tier_group = $3, product_id = $4, duration = $5, conditions = $6, status = $7,
			version = version + 1, updated_at = now()
		WHERE id = $1 AND version = $2
		RETURNING version, created_at, updated_at`,
		v.ID, v.Version, v.TierGroup, v.ProductID, v.Duration, v.Conditions, v.Status).Scan(&v.Version, &v.CreatedAt, &v.UpdatedAt)
	if platformpg.UniqueViolation(err) == "uk_trials_tier_group" {
		return domain.ErrTrialGroupTaken
	}
	if errors.Is(err, pgx.ErrNoRows) {
		var exists bool
		if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM trials WHERE id = $1)`, v.ID).Scan(&exists); err != nil {
			return fmt.Errorf("postgres: update trial: %w", err)
		}
		if exists {
			return domain.ErrTrialConflict
		}
		return domain.ErrTrialNotFound
	}
	if err != nil {
		return fmt.Errorf("postgres: update trial: %w", err)
	}
	return nil
}

func (r *TrialRepository) list(ctx context.Context, query string, args ...any) ([]*domain.Trial, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+trialColumns+` FROM trials `+query, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: list trials: %w", err)
	}
	out, err := pgx.CollectRows(rows, scanTrial)
	if err != nil {
		return nil, fmt.Errorf("postgres: list trials: %w", err)
	}
	return out, nil
}

func (r *TrialRepository) one(ctx context.Context, query string, args ...any) (*domain.Trial, error) {
	out, err := r.list(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, domain.ErrTrialNotFound
	}
	return out[0], nil
}

func (r *TrialRepository) GetTrial(ctx context.Context, id string) (*domain.Trial, error) {
	return r.one(ctx, `WHERE id = $1`, id)
}

func (r *TrialRepository) AllTrials(ctx context.Context) ([]*domain.Trial, error) {
	return r.list(ctx, `ORDER BY created_at, id`)
}

func (r *TrialRepository) ActiveTrials(ctx context.Context) ([]*domain.Trial, error) {
	return r.list(ctx, `WHERE status = 'active' ORDER BY tier_group`)
}

// LockActiveTrial 用 FOR SHARE：并发的领取互不阻塞，修改和停用（UPDATE）等它们提交。等到的修改提交后，Postgres 按新的行
// 重新判断 WHERE：停用了就读不到，换了内容就读到新内容。
func (r *TrialRepository) LockActiveTrial(ctx context.Context, tierGroup string) (*domain.Trial, error) {
	return r.one(ctx, `WHERE tier_group = $1 AND status = 'active' FOR SHARE`, tierGroup)
}
