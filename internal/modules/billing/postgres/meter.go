package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/dbtx"
)

type MeterRepository struct {
	handle *dbtx.Handle
}

func NewMeterRepository(handle *dbtx.Handle) *MeterRepository {
	return &MeterRepository{handle: handle}
}

func (r *MeterRepository) CreateRate(ctx context.Context, v *domain.Rate) error {
	var level *int64
	if v.TierLevel != nil {
		level = new(int64(*v.TierLevel))
	}
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO meter_rates (id, meter_code, tier_level, credits, per_units, effective_from, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, now()) RETURNING created_at`,
		v.ID, v.MeterCode, level, v.Credits, v.PerUnits, v.EffectiveFrom).Scan(&v.CreatedAt)
	if err != nil {
		return fmt.Errorf("postgres: create rate: %w", err)
	}
	return nil
}

func (r *MeterRepository) Rates(ctx context.Context, meterCode string) ([]*domain.Rate, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT id, meter_code, tier_level, credits, per_units, effective_from, created_at FROM meter_rates
		WHERE meter_code = $1 ORDER BY effective_from DESC, id DESC`, meterCode)
	if err != nil {
		return nil, fmt.Errorf("postgres: list rates: %w", err)
	}
	v, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*domain.Rate, error) {
		var v domain.Rate
		var level *int64
		if err := row.Scan(&v.ID, &v.MeterCode, &level, &v.Credits, &v.PerUnits, &v.EffectiveFrom, &v.CreatedAt); err != nil {
			return nil, err
		}
		if level != nil {
			v.TierLevel = new(int(*level))
		}
		return &v, nil
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: list rates: %w", err)
	}
	return v, nil
}
