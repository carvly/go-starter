package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"app.local/internal/modules/user/domain"
	"app.local/internal/platform/dbtx"
)

// VerificationCodeRepository 是 domain.VerificationCodeRepository 的 Postgres 实现。时间一律取数据库的时钟：冷却、
// 过期和发码时间在同一个时钟上比较，多实例的时钟偏差不影响判断。
type VerificationCodeRepository struct {
	handle *dbtx.Handle
}

func NewVerificationCodeRepository(handle *dbtx.Handle) *VerificationCodeRepository {
	return &VerificationCodeRepository{handle: handle}
}

// lockSeed 是 challenge 锁名的 hash 种子，让它和其它模块的 advisory lock（种子 0）落在不同的键上。hash 碰撞只会让
// 两个 challenge 多排一次队，不影响正确性。
const lockSeed = 0x75736572 // "user"

func (r *VerificationCodeRepository) Lock(ctx context.Context, c domain.CodeChallenge) error {
	if _, err := r.handle.Resolve(ctx).Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, $2))`, c.LockKey(), lockSeed); err != nil {
		return fmt.Errorf("postgres: lock verification challenge: %w", err)
	}
	return nil
}

// latestWhere 是"challenge 的最新一行"的条件：login 和 bind / reauth 各走自己的部分索引（user_id 是否为空）。
// 不过滤消费、尝试次数和过期：最新一行失效时不能回退到更旧的码。
func latestWhere(c domain.CodeChallenge) (string, []any) {
	if c.UserID == "" {
		return `user_id IS NULL AND channel = $1 AND target = $2 AND purpose = $3`, []any{c.Channel, c.Target, c.Purpose}
	}
	return `user_id = $4 AND channel = $1 AND target = $2 AND purpose = $3`, []any{c.Channel, c.Target, c.Purpose, c.UserID}
}

func (r *VerificationCodeRepository) ResendAfter(ctx context.Context, c domain.CodeChallenge, interval time.Duration) (time.Duration, error) {
	where, args := latestWhere(c)
	var remaining float64
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		SELECT EXTRACT(EPOCH FROM created_at - clock_timestamp())::float8 FROM verification_codes
		WHERE `+where+` ORDER BY created_at DESC, id DESC LIMIT 1`, args...).Scan(&remaining)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("postgres: verification resend after: %w", err)
	}
	if d := interval + time.Duration(remaining*float64(time.Second)); d > 0 {
		return d, nil
	}
	return 0, nil
}

func (r *VerificationCodeRepository) Replace(ctx context.Context, v *domain.VerificationCode, ttl time.Duration) error {
	q := r.handle.Resolve(ctx)
	where, args := latestWhere(v.Challenge)
	if _, err := q.Exec(ctx, `
		UPDATE verification_codes SET expires_at = now(), updated_at = now()
		WHERE `+where+` AND consumed_at IS NULL AND expires_at > now()`, args...); err != nil {
		return fmt.Errorf("postgres: expire old verification codes: %w", err)
	}
	var userID *string
	if v.Challenge.UserID != "" {
		userID = &v.Challenge.UserID
	}
	err := q.QueryRow(ctx, `
		INSERT INTO verification_codes (id, user_id, channel, target, purpose, code_hmac, attempts, expires_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, 0, now() + make_interval(secs => $7), now(), now())
		RETURNING expires_at, created_at`,
		v.ID, userID, v.Challenge.Channel, v.Challenge.Target, v.Challenge.Purpose, v.CodeHMAC, ttl.Seconds(),
	).Scan(&v.ExpiresAt, &v.CreatedAt)
	if err != nil {
		return fmt.Errorf("postgres: create verification code: %w", err)
	}
	return nil
}

// ConsumeLatest 用一条 UPDATE 完成"选最新一行 → 判断仍有效 → 计一次尝试 → 正确时标记消费"。外层 WHERE 重复有效条件：
// 并发提交在行锁上排队，后到的按已更新的行重新判断，attempts 不会超过上限，正确的码也只会成功一次。
func (r *VerificationCodeRepository) ConsumeLatest(ctx context.Context, c domain.CodeChallenge, codeHMAC string, maxAttempts int) (bool, error) {
	where, args := latestWhere(c)
	n := len(args)
	args = append(args, codeHMAC, maxAttempts)
	var ok bool
	err := r.handle.Resolve(ctx).QueryRow(ctx, fmt.Sprintf(`
		UPDATE verification_codes
		SET attempts = attempts + 1,
		    consumed_at = CASE WHEN code_hmac = $%[1]d THEN now() ELSE consumed_at END,
		    updated_at = now()
		WHERE id = (SELECT id FROM verification_codes WHERE %[3]s ORDER BY created_at DESC, id DESC LIMIT 1)
		  AND consumed_at IS NULL AND attempts < $%[2]d AND expires_at > now()
		RETURNING consumed_at IS NOT NULL`, n+1, n+2, where), args...).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("postgres: consume verification code: %w", err)
	}
	return ok, nil
}

func (r *VerificationCodeRepository) PurgeExpired(ctx context.Context, now time.Time) (int64, error) {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `DELETE FROM verification_codes WHERE expires_at < $1`, now)
	if err != nil {
		return 0, fmt.Errorf("postgres: purge verification codes: %w", err)
	}
	return tag.RowsAffected(), nil
}

var _ domain.VerificationCodeRepository = (*VerificationCodeRepository)(nil)

// VerificationCounterRepository 是 domain.VerificationCounterRepository 的 Postgres 实现。
type VerificationCounterRepository struct {
	handle *dbtx.Handle
}

func NewVerificationCounterRepository(handle *dbtx.Handle) *VerificationCounterRepository {
	return &VerificationCounterRepository{handle: handle}
}

// Allow 是一条原子 upsert：未达上限时加一并返回行，已达上限时 WHERE 不成立、不返回行。并发的请求在行锁上排队，
// 多实例同库也不会超过上限。
func (r *VerificationCounterRepository) Allow(ctx context.Context, key string, windowStart time.Time, window time.Duration, limit int64) (bool, error) {
	if limit <= 0 {
		return false, nil
	}
	var count int64
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO verification_counters (key, window_start, count, expires_at, created_at, updated_at)
		VALUES ($1, $2, 1, $3, now(), now())
		ON CONFLICT (key, window_start) DO UPDATE
		SET count = verification_counters.count + 1, updated_at = now()
		WHERE verification_counters.count < $4
		RETURNING count`, key, windowStart, windowStart.Add(window), limit).Scan(&count)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("postgres: verification counter: %w", err)
	}
	return true, nil
}

func (r *VerificationCounterRepository) PurgeExpired(ctx context.Context, now time.Time) (int64, error) {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `DELETE FROM verification_counters WHERE expires_at < $1`, now)
	if err != nil {
		return 0, fmt.Errorf("postgres: purge verification counters: %w", err)
	}
	return tag.RowsAffected(), nil
}

var _ domain.VerificationCounterRepository = (*VerificationCounterRepository)(nil)
