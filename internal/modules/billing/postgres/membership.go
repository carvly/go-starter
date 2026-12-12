package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/dbtx"
	platformpg "app.local/internal/platform/postgres"
)

type MembershipRepository struct {
	handle *dbtx.Handle
}

func NewMembershipRepository(handle *dbtx.Handle) *MembershipRepository {
	return &MembershipRepository{handle: handle}
}

// LockUser 用事务级 advisory lock：要排队的是“往时间线上放新的时长”，行锁锁不住还不存在的行。
func (r *MembershipRepository) LockUser(ctx context.Context, userID string) error {
	if err := requireTx(ctx, r.handle); err != nil {
		return err
	}
	if _, err := r.handle.Resolve(ctx).Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "billing:membership:"+userID); err != nil {
		return fmt.Errorf("postgres: lock user membership: %w", err)
	}
	return nil
}

const termColumns = `id, user_id, level, source_type, source_id, granted_at, duration, count, revoked_at, created_at, updated_at`

func scanTerm(row pgx.CollectableRow) (*domain.Term, error) {
	var v domain.Term
	err := row.Scan(&v.ID, &v.UserID, &v.Level, &v.SourceType, &v.SourceID, &v.GrantedAt, &v.Duration, &v.Count, &v.RevokedAt, &v.CreatedAt, &v.UpdatedAt)
	return &v, err
}

func (r *MembershipRepository) CreateTerm(ctx context.Context, v *domain.Term) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO membership_terms (id, user_id, level, source_type, source_id, granted_at, duration, count,
			revoked_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now(), now()) RETURNING created_at, updated_at`,
		v.ID, v.UserID, v.Level, v.SourceType, v.SourceID, v.GrantedAt, v.Duration, v.Count, v.RevokedAt).Scan(&v.CreatedAt, &v.UpdatedAt)
	if err != nil {
		return fmt.Errorf("postgres: create membership term: %w", err)
	}
	return nil
}

func (r *MembershipRepository) SaveTerm(ctx context.Context, v *domain.Term) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		UPDATE membership_terms SET revoked_at = $2, updated_at = now() WHERE id = $1 RETURNING updated_at`,
		v.ID, v.RevokedAt).Scan(&v.UpdatedAt)
	if err != nil {
		return fmt.Errorf("postgres: save membership term: %w", err)
	}
	return nil
}

func (r *MembershipRepository) terms(ctx context.Context, where string, args ...any) ([]*domain.Term, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+termColumns+` FROM membership_terms WHERE `+where+` ORDER BY granted_at, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: list membership terms: %w", err)
	}
	v, err := pgx.CollectRows(rows, scanTerm)
	if err != nil {
		return nil, fmt.Errorf("postgres: list membership terms: %w", err)
	}
	return v, nil
}

func (r *MembershipRepository) TermsByUser(ctx context.Context, userID string) ([]*domain.Term, error) {
	return r.terms(ctx, `user_id = $1`, userID)
}

func (r *MembershipRepository) TermBySource(ctx context.Context, sourceType domain.SourceType, sourceID string) (*domain.Term, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+termColumns+` FROM membership_terms WHERE source_type = $1 AND source_id = $2`,
		sourceType, sourceID)
	if err != nil {
		return nil, fmt.Errorf("postgres: get membership term: %w", err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanTerm)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrTermNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: get membership term: %w", err)
	}
	return v, nil
}

const segmentColumns = `id, user_id, level, source_type, source_id, coalesce(term_id::text, ''), coalesce(product_id::text, ''),
	starts_at, ends_at, created_at`

func scanSegment(row pgx.CollectableRow) (*domain.Segment, error) {
	var v domain.Segment
	err := row.Scan(&v.ID, &v.UserID, &v.Level, &v.SourceType, &v.SourceID, &v.TermID, &v.ProductID, &v.StartsAt, &v.EndsAt, &v.CreatedAt)
	return &v, err
}

func (r *MembershipRepository) segments(ctx context.Context, where string, args ...any) ([]*domain.Segment, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+segmentColumns+` FROM membership_segments WHERE `+where+` ORDER BY starts_at, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: list membership segments: %w", err)
	}
	v, err := pgx.CollectRows(rows, scanSegment)
	if err != nil {
		return nil, fmt.Errorf("postgres: list membership segments: %w", err)
	}
	return v, nil
}

func (r *MembershipRepository) Segments(ctx context.Context, userID string) ([]*domain.Segment, error) {
	return r.segments(ctx, `user_id = $1`, userID)
}

func (r *MembershipRepository) PageSegmentsByUser(ctx context.Context, userID string, p page.Request) (page.Result[*domain.Segment], error) {
	var w platformpg.Where
	w.Eq("user_id", userID)
	return platformpg.ListPage(ctx, r.handle.Resolve(ctx), "membership_segments", segmentColumns, w, page.Sort{Field: "starts_at", Desc: true}, p, scanSegment)
}

func (r *MembershipRepository) SegmentsBySource(ctx context.Context, sourceType domain.SourceType, sourceID string) ([]*domain.Segment, error) {
	return r.segments(ctx, `source_id = $2 AND source_type = $1`, sourceType, sourceID)
}

func (r *MembershipRepository) InsertSegment(ctx context.Context, v *domain.Segment) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO membership_segments (id, user_id, level, source_type, source_id, term_id, product_id, starts_at, ends_at, created_at)
		VALUES ($1, $2, $3, $4, $5, nullif($6, '')::uuid, nullif($7, '')::uuid, $8, $9, now()) RETURNING created_at`,
		v.ID, v.UserID, v.Level, v.SourceType, v.SourceID, v.TermID, v.ProductID, v.StartsAt, v.EndsAt).Scan(&v.CreatedAt)
	if err != nil {
		return fmt.Errorf("postgres: insert membership segment: %w", err)
	}
	return nil
}

func (r *MembershipRepository) EndSegment(ctx context.Context, id string, endsAt time.Time) error {
	if _, err := r.handle.Resolve(ctx).Exec(ctx, `UPDATE membership_segments SET ends_at = $2 WHERE id = $1`, id, endsAt); err != nil {
		return fmt.Errorf("postgres: end membership segment: %w", err)
	}
	return nil
}

func (r *MembershipRepository) DeleteSegment(ctx context.Context, id string) error {
	if _, err := r.handle.Resolve(ctx).Exec(ctx, `DELETE FROM membership_segments WHERE id = $1`, id); err != nil {
		return fmt.Errorf("postgres: delete membership segment: %w", err)
	}
	return nil
}

const stateColumns = `user_id, level, valid_until, version, updated_at`

func scanState(row pgx.CollectableRow) (*domain.MembershipState, error) {
	var v domain.MembershipState
	err := row.Scan(&v.UserID, &v.Level, &v.ValidUntil, &v.Version, &v.UpdatedAt)
	return &v, err
}

func (r *MembershipRepository) LockState(ctx context.Context, userID string) (*domain.MembershipState, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	q := r.handle.Resolve(ctx)
	if _, err := q.Exec(ctx, `
		INSERT INTO membership_states (user_id, created_at, updated_at) VALUES ($1, now(), now()) ON CONFLICT (user_id) DO NOTHING`, userID); err != nil {
		return nil, fmt.Errorf("postgres: lock membership state: %w", err)
	}
	rows, err := q.Query(ctx, `SELECT `+stateColumns+` FROM membership_states WHERE user_id = $1 FOR UPDATE`, userID)
	if err != nil {
		return nil, fmt.Errorf("postgres: lock membership state: %w", err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanState)
	if err != nil {
		return nil, fmt.Errorf("postgres: lock membership state: %w", err)
	}
	return v, nil
}

func (r *MembershipRepository) SaveState(ctx context.Context, v *domain.MembershipState) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		UPDATE membership_states SET level = $2, valid_until = $3, version = $4, updated_at = now() WHERE user_id = $1 RETURNING updated_at`,
		v.UserID, v.Level, v.ValidUntil, v.Version).Scan(&v.UpdatedAt)
	if err != nil {
		return fmt.Errorf("postgres: save membership state: %w", err)
	}
	return nil
}

func (r *MembershipRepository) State(ctx context.Context, userID string) (*domain.MembershipState, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+stateColumns+` FROM membership_states WHERE user_id = $1`, userID)
	if err != nil {
		return nil, fmt.Errorf("postgres: get membership state: %w", err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanState)
	if errors.Is(err, pgx.ErrNoRows) {
		return &domain.MembershipState{UserID: userID}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: get membership state: %w", err)
	}
	return v, nil
}

func (r *MembershipRepository) DueStates(ctx context.Context, now time.Time, limit int) ([]*domain.MembershipState, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT `+stateColumns+` FROM membership_states WHERE valid_until <= $1 ORDER BY valid_until, user_id LIMIT $2`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: due membership states: %w", err)
	}
	v, err := pgx.CollectRows(rows, scanState)
	if err != nil {
		return nil, fmt.Errorf("postgres: due membership states: %w", err)
	}
	return v, nil
}

func (r *MembershipRepository) CreateChanges(ctx context.Context, items []*domain.MembershipChange) error {
	q := r.handle.Resolve(ctx)
	for _, v := range items {
		before, err := json.Marshal(v.Before)
		if err != nil {
			return fmt.Errorf("postgres: encode membership change: %w", err)
		}
		after, err := json.Marshal(v.After)
		if err != nil {
			return fmt.Errorf("postgres: encode membership change: %w", err)
		}
		err = q.QueryRow(ctx, `
			INSERT INTO membership_changes (id, user_id, term_id, source_type, source_id, level, kind, cause, cause_id, before, after, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, now()) RETURNING created_at`,
			v.ID, v.UserID, v.TermID, v.SourceType, v.SourceID, v.Level, v.Kind, v.Cause, v.CauseID, before, after).Scan(&v.CreatedAt)
		if err != nil {
			return fmt.Errorf("postgres: create membership change: %w", err)
		}
	}
	return nil
}

const changeColumns = `id, user_id, term_id, source_type, source_id, level, kind, cause, cause_id, before, after, created_at`

func scanChange(row pgx.CollectableRow) (*domain.MembershipChange, error) {
	var v domain.MembershipChange
	var before, after []byte
	if err := row.Scan(&v.ID, &v.UserID, &v.TermID, &v.SourceType, &v.SourceID, &v.Level, &v.Kind, &v.Cause, &v.CauseID, &before, &after,
		&v.CreatedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(before, &v.Before); err != nil {
		return nil, fmt.Errorf("postgres: decode membership change %s: %w", v.ID, err)
	}
	if err := json.Unmarshal(after, &v.After); err != nil {
		return nil, fmt.Errorf("postgres: decode membership change %s: %w", v.ID, err)
	}
	return &v, nil
}

func (r *MembershipRepository) changes(ctx context.Context, where, order string, args ...any) ([]*domain.MembershipChange, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+changeColumns+` FROM membership_changes WHERE `+where+` ORDER BY `+order, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: list membership changes: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanChange)
	if err != nil {
		return nil, fmt.Errorf("postgres: list membership changes: %w", err)
	}
	return items, nil
}

func (r *MembershipRepository) ChangesBySource(ctx context.Context, sourceType domain.SourceType, sourceID string) ([]*domain.MembershipChange, error) {
	return r.changes(ctx, `source_id = $2 AND source_type = $1`, `created_at, id`, sourceType, sourceID)
}

func (r *MembershipRepository) ChangesByCause(ctx context.Context, cause domain.ChangeCause, causeID string) ([]*domain.MembershipChange, error) {
	return r.changes(ctx, `cause_id = $2 AND cause = $1`, `created_at, id`, cause, causeID)
}

func (r *MembershipRepository) PageChangesByUser(ctx context.Context, userID string, p page.Request) (page.Result[*domain.MembershipChange], error) {
	var w platformpg.Where
	w.Eq("user_id", userID)
	return platformpg.ListPage(ctx, r.handle.Resolve(ctx), "membership_changes", changeColumns, w, page.Sort{Field: "created_at", Desc: true}, p, scanChange)
}
