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

type MeterRepository struct {
	handle *dbtx.Handle
}

func NewMeterRepository(handle *dbtx.Handle) *MeterRepository {
	return &MeterRepository{handle: handle}
}

const meterColumns = `code, name, unit, quota_key, tier_group, version, created_at, updated_at`

func scanMeter(row pgx.CollectableRow) (*domain.Meter, error) {
	var v domain.Meter
	err := row.Scan(&v.Code, &v.Name, &v.Unit, &v.QuotaKey, &v.TierGroup, &v.Version, &v.CreatedAt, &v.UpdatedAt)
	return &v, err
}

func (r *MeterRepository) CreateMeter(ctx context.Context, v *domain.Meter) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO meters (code, name, unit, quota_key, tier_group, version, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, now(), now()) RETURNING created_at, updated_at`,
		v.Code, v.Name, v.Unit, v.QuotaKey, v.TierGroup, v.Version).Scan(&v.CreatedAt, &v.UpdatedAt)
	if platformpg.UniqueViolation(err) == "pk_meters" {
		return domain.ErrMeterCodeTaken
	}
	if err != nil {
		return fmt.Errorf("postgres: create meter: %w", err)
	}
	return nil
}

func (r *MeterRepository) UpdateMeter(ctx context.Context, v *domain.Meter) error {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		UPDATE meters SET name = $2, unit = $3, version = version + 1, updated_at = now()
		WHERE code = $1 AND version = $4 RETURNING `+meterColumns, v.Code, v.Name, v.Unit, v.Version)
	if err != nil {
		return fmt.Errorf("postgres: update meter: %w", err)
	}
	got, err := pgx.CollectExactlyOneRow(rows, scanMeter)
	if errors.Is(err, pgx.ErrNoRows) {
		if _, getErr := r.GetMeter(ctx, v.Code); getErr != nil {
			return getErr
		}
		return domain.ErrMeterConflict
	}
	if err != nil {
		return fmt.Errorf("postgres: update meter: %w", err)
	}
	*v = *got
	return nil
}

func (r *MeterRepository) GetMeter(ctx context.Context, code string) (*domain.Meter, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+meterColumns+` FROM meters WHERE code = $1`, code)
	if err != nil {
		return nil, fmt.Errorf("postgres: get meter: %w", err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanMeter)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrMeterNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: get meter: %w", err)
	}
	return v, nil
}

func (r *MeterRepository) ListMeters(ctx context.Context) ([]*domain.Meter, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+meterColumns+` FROM meters ORDER BY code`)
	if err != nil {
		return nil, fmt.Errorf("postgres: list meters: %w", err)
	}
	v, err := pgx.CollectRows(rows, scanMeter)
	if err != nil {
		return nil, fmt.Errorf("postgres: list meters: %w", err)
	}
	return v, nil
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
