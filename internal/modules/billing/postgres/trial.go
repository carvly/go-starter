package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/dbtx"
)

// TrialRepository 实现 domain.TrialRepository：trials 全项目一行（id 固定为 1）。
type TrialRepository struct {
	handle *dbtx.Handle
}

func NewTrialRepository(handle *dbtx.Handle) *TrialRepository {
	return &TrialRepository{handle: handle}
}

const trialColumns = `enabled, level, duration, conditions, version, updated_at`

func (r *TrialRepository) one(ctx context.Context, suffix string) (*domain.Trial, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+trialColumns+` FROM trials WHERE id = 1`+suffix)
	if err != nil {
		return nil, fmt.Errorf("postgres: get trial: %w", err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (*domain.Trial, error) {
		var v domain.Trial
		err := row.Scan(&v.Enabled, &v.Level, &v.Duration, &v.Conditions, &v.Version, &v.UpdatedAt)
		return &v, err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return &domain.Trial{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: get trial: %w", err)
	}
	return v, nil
}

func (r *TrialRepository) GetTrial(ctx context.Context) (*domain.Trial, error) {
	return r.one(ctx, ``)
}

// LockTrial 用 FOR SHARE：并发的领取互不阻塞，保存（UPDATE）等它们提交。从没保存过时没有行可锁，返回未启用的设置，
// 领取照样按不能领处理。
func (r *TrialRepository) LockTrial(ctx context.Context) (*domain.Trial, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	return r.one(ctx, ` FOR SHARE`)
}

// SaveTrial 是乐观锁的 upsert：版本 0 只能在还没有行时插入，否则要等于库里的版本。
func (r *TrialRepository) SaveTrial(ctx context.Context, v *domain.Trial) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO trials (id, enabled, level, duration, conditions, version, updated_at) VALUES (1, $2, $3, $4, $5, 1, now())
		ON CONFLICT (id) DO UPDATE SET enabled = EXCLUDED.enabled, level = EXCLUDED.level, duration = EXCLUDED.duration,
			conditions = EXCLUDED.conditions, version = trials.version + 1, updated_at = now()
		WHERE trials.version = $1
		RETURNING version, updated_at`,
		v.Version, v.Enabled, v.Level, v.Duration, v.Conditions).Scan(&v.Version, &v.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrTrialConflict
	}
	if err != nil {
		return fmt.Errorf("postgres: save trial: %w", err)
	}
	return nil
}
