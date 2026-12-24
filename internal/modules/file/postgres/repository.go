// Package postgres 是 file 的 Repository 实现（pgx/v5，经 dbtx.Handle 取连接）。时间判断一律用数据库时钟。
package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"app.local/internal/modules/file/domain"
	"app.local/internal/platform/dbtx"
)

type Repository struct {
	handle *dbtx.Handle
}

func NewRepository(handle *dbtx.Handle) *Repository { return &Repository{handle: handle} }

const columns = `id, purpose, owner_kind, owner_id, visibility, declared_mime, declared_size, object_key, etag, mime, size,
	original_name, status, complete_attempts, last_attempt_at, created_at, ready_at, deleting_at, deleted_at, updated_at`

func scan(row pgx.CollectableRow) (*domain.File, error) {
	var f domain.File
	err := row.Scan(&f.ID, &f.Purpose, &f.Owner.Kind, &f.Owner.ID, &f.Visibility, &f.DeclaredMIME, &f.DeclaredSize, &f.ObjectKey,
		&f.ETag, &f.MIME, &f.Size, &f.OriginalName, &f.Status, &f.CompleteAttempts, &f.LastAttemptAt, &f.CreatedAt, &f.ReadyAt,
		&f.DeletingAt, &f.DeletedAt, &f.UpdatedAt)
	return &f, err
}

func (r *Repository) Insert(ctx context.Context, f *domain.File) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO files (id, purpose, owner_kind, owner_id, visibility, declared_mime, declared_size, object_key, original_name, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING created_at, updated_at`,
		f.ID, f.Purpose, f.Owner.Kind, f.Owner.ID, f.Visibility, f.DeclaredMIME, f.DeclaredSize, f.ObjectKey, f.OriginalName,
		domain.StatusPending).Scan(&f.CreatedAt, &f.UpdatedAt)
	if err != nil {
		return fmt.Errorf("postgres: insert file: %w", err)
	}
	f.Status = domain.StatusPending
	return nil
}

func (r *Repository) one(ctx context.Context, op, sql string, args ...any) (*domain.File, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: %s file: %w", op, err)
	}
	f, err := pgx.CollectExactlyOneRow(rows, scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: %s file: %w", op, err)
	}
	return f, nil
}

func (r *Repository) Get(ctx context.Context, id string) (*domain.File, error) {
	return r.one(ctx, "get", `SELECT `+columns+` FROM files WHERE id = $1`, id)
}

func (r *Repository) GetMany(ctx context.Context, ids []string) (map[string]*domain.File, error) {
	out := map[string]*domain.File{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+columns+` FROM files WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, fmt.Errorf("postgres: get files: %w", err)
	}
	files, err := pgx.CollectRows(rows, scan)
	if err != nil {
		return nil, fmt.Errorf("postgres: get files: %w", err)
	}
	for _, f := range files {
		out[f.ID] = f
	}
	return out, nil
}

func (r *Repository) Lock(ctx context.Context, id string) (*domain.File, time.Time, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+columns+`, now() FROM files WHERE id = $1 FOR UPDATE`, id)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("postgres: lock file: %w", err)
	}
	var now time.Time
	f, err := pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (*domain.File, error) {
		var f domain.File
		err := row.Scan(&f.ID, &f.Purpose, &f.Owner.Kind, &f.Owner.ID, &f.Visibility, &f.DeclaredMIME, &f.DeclaredSize, &f.ObjectKey,
			&f.ETag, &f.MIME, &f.Size, &f.OriginalName, &f.Status, &f.CompleteAttempts, &f.LastAttemptAt, &f.CreatedAt, &f.ReadyAt,
			&f.DeletingAt, &f.DeletedAt, &f.UpdatedAt, &now)
		return &f, err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, time.Time{}, domain.ErrNotFound
	}
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("postgres: lock file: %w", err)
	}
	return f, now, nil
}

func (r *Repository) RecordAttempt(ctx context.Context, id string) error {
	_, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE files SET complete_attempts = complete_attempts + 1, last_attempt_at = now(), updated_at = now() WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("postgres: record file attempt: %w", err)
	}
	return nil
}

func (r *Repository) MarkReady(ctx context.Context, id, etag, mime string, size int64) (bool, error) {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE files SET status = $2, etag = $3, mime = $4, size = $5, ready_at = now(), updated_at = now()
		WHERE id = $1 AND status = $6`, id, domain.StatusReady, etag, mime, size, domain.StatusPending)
	if err != nil {
		return false, fmt.Errorf("postgres: mark file ready: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (r *Repository) Reject(ctx context.Context, id string) (bool, error) {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE files SET status = $2, deleting_at = now(), updated_at = now() WHERE id = $1 AND status = $3`,
		id, domain.StatusDeleting, domain.StatusPending)
	if err != nil {
		return false, fmt.Errorf("postgres: reject file: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// ExpirePending 的条件在外层 WHERE 里再写一遍：等行锁时 Postgres 按新版本重新判断外层条件（子查询里的不会），并发的确认
// 先提交了新的 last_attempt_at，这一行就不再满足。
func (r *Repository) ExpirePending(ctx context.Context, window, protection time.Duration, limit int) (int, error) {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE files SET status = $1, deleting_at = now(), updated_at = now()
		WHERE id IN (
			SELECT id FROM files
			WHERE status = $2 AND created_at < now() - $3::interval
			  AND (last_attempt_at IS NULL OR last_attempt_at < now() - $4::interval)
			ORDER BY created_at LIMIT $5)
		  AND status = $2 AND created_at < now() - $3::interval
		  AND (last_attempt_at IS NULL OR last_attempt_at < now() - $4::interval)`,
		domain.StatusDeleting, domain.StatusPending, window, protection, limit)
	if err != nil {
		return 0, fmt.Errorf("postgres: expire pending files: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

func (r *Repository) DeletableAfter(ctx context.Context, afterID string, protection time.Duration, limit int) ([]domain.File, error) {
	if afterID == "" {
		afterID = "00000000-0000-0000-0000-000000000000"
	}
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+columns+` FROM files
		WHERE status = $1 AND id > $2 AND (last_attempt_at IS NULL OR last_attempt_at < now() - $3::interval)
		ORDER BY id LIMIT $4`, domain.StatusDeleting, afterID, protection, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: deletable files: %w", err)
	}
	files, err := pgx.CollectRows(rows, scan)
	if err != nil {
		return nil, fmt.Errorf("postgres: deletable files: %w", err)
	}
	out := make([]domain.File, len(files))
	for i, f := range files {
		out[i] = *f
	}
	return out, nil
}

func (r *Repository) MarkDeleted(ctx context.Context, id string) error {
	_, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE files SET status = $2, deleted_at = now(), updated_at = now() WHERE id = $1 AND status = $3`,
		id, domain.StatusDeleted, domain.StatusDeleting)
	if err != nil {
		return fmt.Errorf("postgres: mark file deleted: %w", err)
	}
	return nil
}

// MarkOwnerDeleting 的在途判断用 RETURNING 的 last_attempt_at：UPDATE 拿到行锁之后才求值，与确认登记的行锁串行；行进入
// deleting 后不会再有确认登记，这个值就是最终值。外层 WHERE 同样重复子查询的条件，理由见 ExpirePending。
func (r *Repository) MarkOwnerDeleting(ctx context.Context, owner domain.Owner, protection time.Duration, limit int) ([]domain.Marked, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		UPDATE files SET status = $1, deleting_at = now(), updated_at = now()
		WHERE id IN (
			SELECT id FROM files WHERE owner_kind = $2 AND owner_id = $3 AND status IN ($4, $5) ORDER BY id LIMIT $6)
		  AND owner_kind = $2 AND owner_id = $3 AND status IN ($4, $5)
		RETURNING `+columns+`, (last_attempt_at IS NOT NULL AND last_attempt_at >= now() - $7::interval)`,
		domain.StatusDeleting, owner.Kind, owner.ID, domain.StatusPending, domain.StatusReady, limit, protection)
	if err != nil {
		return nil, fmt.Errorf("postgres: mark owner files deleting: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Marked, error) {
		var m domain.Marked
		f := &m.File
		err := row.Scan(&f.ID, &f.Purpose, &f.Owner.Kind, &f.Owner.ID, &f.Visibility, &f.DeclaredMIME, &f.DeclaredSize, &f.ObjectKey,
			&f.ETag, &f.MIME, &f.Size, &f.OriginalName, &f.Status, &f.CompleteAttempts, &f.LastAttemptAt, &f.CreatedAt, &f.ReadyAt,
			&f.DeletingAt, &f.DeletedAt, &f.UpdatedAt, &m.InFlight)
		return m, err
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: mark owner files deleting: %w", err)
	}
	return out, nil
}

func (r *Repository) OwnersAfter(ctx context.Context, kind domain.OwnerKind, afterID string, limit int) ([]string, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT DISTINCT owner_id FROM files WHERE owner_kind = $1 AND owner_id > $2 AND status <> $3 ORDER BY owner_id LIMIT $4`,
		kind, afterID, domain.StatusDeleted, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: file owners: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("postgres: file owners: %w", err)
	}
	return ids, nil
}

func (r *Repository) PurgeDeleted(ctx context.Context, olderThan time.Duration) (int64, error) {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `DELETE FROM files WHERE status = $1 AND deleted_at < now() - $2::interval`,
		domain.StatusDeleted, olderThan)
	if err != nil {
		return 0, fmt.Errorf("postgres: purge deleted files: %w", err)
	}
	return tag.RowsAffected(), nil
}

var _ domain.Repository = (*Repository)(nil)

// CounterRepository 是 file_upload_counters。
type CounterRepository struct {
	handle *dbtx.Handle
}

func NewCounterRepository(handle *dbtx.Handle) *CounterRepository {
	return &CounterRepository{handle: handle}
}

// Consume 的每个计数项是一条带条件的 upsert：超限时 DO UPDATE 的 WHERE 不成立、不返回行。新建的行（当日第一次）也要
// 满足限额，所以单次就超过的在这里先拒绝。
func (r *CounterRepository) Consume(ctx context.Context, owner domain.Owner, size int64, q domain.Quota) error {
	if (q.OwnerDailyBytes > 0 && size > q.OwnerDailyBytes) || q.OwnerDailyUploads < 0 {
		return domain.ErrQuotaExceeded
	}
	if q.DailyBytesBudget > 0 && size > q.DailyBytesBudget {
		return domain.ErrBudgetExhausted
	}
	ok, err := r.add(ctx, string(owner.Kind)+":"+owner.ID, size, q.OwnerDailyUploads, q.OwnerDailyBytes)
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrQuotaExceeded
	}
	if ok, err = r.add(ctx, "*", size, 0, q.DailyBytesBudget); err != nil {
		return err
	}
	if !ok {
		return domain.ErrBudgetExhausted
	}
	return nil
}

func (r *CounterRepository) add(ctx context.Context, key string, size, maxUploads, maxBytes int64) (bool, error) {
	var n int64
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO file_upload_counters AS c (key, day, uploads, bytes) VALUES ($1, (now() AT TIME ZONE 'UTC')::date, 1, $2)
		ON CONFLICT (key, day) DO UPDATE SET uploads = c.uploads + 1, bytes = c.bytes + $2, updated_at = now()
		WHERE ($3::bigint = 0 OR c.uploads + 1 <= $3) AND ($4::bigint = 0 OR c.bytes + $2 <= $4)
		RETURNING uploads`, key, size, maxUploads, maxBytes).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("postgres: file upload counter: %w", err)
	}
	return true, nil
}

func (r *CounterRepository) PurgeOlderThan(ctx context.Context, days int) (int64, error) {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		DELETE FROM file_upload_counters WHERE day < (now() AT TIME ZONE 'UTC')::date - $1::int`, days)
	if err != nil {
		return 0, fmt.Errorf("postgres: purge file upload counters: %w", err)
	}
	return tag.RowsAffected(), nil
}

var _ domain.CounterRepository = (*CounterRepository)(nil)
