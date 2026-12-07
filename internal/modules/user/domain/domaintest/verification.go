package domaintest

import (
	"context"
	"slices"
	"sync"
	"time"

	"app.local/internal/modules/user/domain"
)

// VerificationCodeRepository 是 domain.VerificationCodeRepository 的内存实现。Lock 只记录调用：fake 不模拟事务和锁的
// 生命周期，并发互斥由 Postgres 集成测试验收。
type VerificationCodeRepository struct {
	mu    sync.Mutex
	rows  []*domain.VerificationCode
	Locks []domain.CodeChallenge
	// Now 为 nil 时用 time.Now；测试改它来模拟时间流逝。
	Now func() time.Time
}

func NewVerificationCodeRepository() *VerificationCodeRepository {
	return &VerificationCodeRepository{}
}

func (f *VerificationCodeRepository) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

func (f *VerificationCodeRepository) Lock(_ context.Context, c domain.CodeChallenge) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Locks = append(f.Locks, c)
	return nil
}

// latest 按 created_at、id 倒序取 challenge 的最新一行，不看是否有效。调用方持有 f.mu。
func (f *VerificationCodeRepository) latest(c domain.CodeChallenge) *domain.VerificationCode {
	var out *domain.VerificationCode
	for _, v := range f.rows {
		if v.Challenge != c {
			continue
		}
		if out == nil || v.CreatedAt.After(out.CreatedAt) || (v.CreatedAt.Equal(out.CreatedAt) && v.ID > out.ID) {
			out = v
		}
	}
	return out
}

func (f *VerificationCodeRepository) ResendAfter(_ context.Context, c domain.CodeChallenge, interval time.Duration) (time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := f.latest(c)
	if v == nil {
		return 0, nil
	}
	if d := v.CreatedAt.Add(interval).Sub(f.now()); d > 0 {
		return d, nil
	}
	return 0, nil
}

func (f *VerificationCodeRepository) Replace(_ context.Context, v *domain.VerificationCode, ttl time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	for _, old := range f.rows {
		if old.Challenge == v.Challenge && old.ConsumedAt == nil && old.ExpiresAt.After(now) {
			old.ExpiresAt = now
		}
	}
	v.CreatedAt, v.ExpiresAt, v.Attempts, v.ConsumedAt = now, now.Add(ttl), 0, nil
	f.rows = append(f.rows, new(*v))
	return nil
}

func (f *VerificationCodeRepository) ConsumeLatest(_ context.Context, c domain.CodeChallenge, codeHMAC string, maxAttempts int) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	v := f.latest(c)
	if v == nil || v.ConsumedAt != nil || v.Attempts >= maxAttempts || !v.ExpiresAt.After(now) {
		return false, nil
	}
	v.Attempts++
	if v.CodeHMAC != codeHMAC {
		return false, nil
	}
	v.ConsumedAt = &now
	return true, nil
}

func (f *VerificationCodeRepository) PurgeExpired(_ context.Context, now time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	before := len(f.rows)
	f.rows = slices.DeleteFunc(f.rows, func(v *domain.VerificationCode) bool { return v.ExpiresAt.Before(now) })
	return int64(before - len(f.rows)), nil
}

// All 返回全部行的副本，测试断言用。
func (f *VerificationCodeRepository) All() []domain.VerificationCode {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.VerificationCode, len(f.rows))
	for i, v := range f.rows {
		out[i] = *v
	}
	return out
}

var _ domain.VerificationCodeRepository = (*VerificationCodeRepository)(nil)

// VerificationCounterRepository 是 domain.VerificationCounterRepository 的内存实现。
type VerificationCounterRepository struct {
	mu   sync.Mutex
	rows map[counterKey]*counterRow
}

type counterKey struct {
	key   string
	start time.Time
}

type counterRow struct {
	count     int64
	expiresAt time.Time
}

func NewVerificationCounterRepository() *VerificationCounterRepository {
	return &VerificationCounterRepository{rows: map[counterKey]*counterRow{}}
}

func (f *VerificationCounterRepository) Allow(_ context.Context, key string, windowStart time.Time, window time.Duration, limit int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := counterKey{key: key, start: windowStart.UTC()}
	row, ok := f.rows[k]
	if !ok {
		if limit <= 0 {
			return false, nil
		}
		f.rows[k] = &counterRow{count: 1, expiresAt: windowStart.Add(window)}
		return true, nil
	}
	if row.count >= limit {
		return false, nil
	}
	row.count++
	return true, nil
}

func (f *VerificationCounterRepository) PurgeExpired(_ context.Context, now time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for k, v := range f.rows {
		if v.expiresAt.Before(now) {
			delete(f.rows, k)
			n++
		}
	}
	return n, nil
}

// Count 返回 key 在 windowStart 窗口的计数，测试断言用。
func (f *VerificationCounterRepository) Count(key string, windowStart time.Time) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.rows[counterKey{key: key, start: windowStart.UTC()}]; ok {
		return v.count
	}
	return 0
}

var _ domain.VerificationCounterRepository = (*VerificationCounterRepository)(nil)

// CodeSender 记录发出的验证码；Err 非 nil 时发送失败（码已经发出的情况也按失败返回）。
type CodeSender struct {
	mu   sync.Mutex
	Sent []domain.CodeMessage
	Err  error
}

func (f *CodeSender) SendCode(_ context.Context, msg domain.CodeMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Sent = append(f.Sent, msg)
	return f.Err
}

// Last 返回最近发出的一条，没有时测试失败。
func (f *CodeSender) Last(t interface {
	Helper()
	Fatal(...any)
}) domain.CodeMessage {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.Sent) == 0 {
		t.Fatal("没有发出验证码")
	}
	return f.Sent[len(f.Sent)-1]
}

// Count 返回发出的条数。
func (f *CodeSender) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.Sent)
}

// Captcha 只接受 Valid 里的凭证；Err 非 nil 时模拟供应商不可用。
type Captcha struct {
	mu    sync.Mutex
	Valid map[string]bool
	Err   error
	Calls int
}

// PassingCaptcha 接受凭证 "ok"。
func PassingCaptcha() *Captcha {
	return &Captcha{Valid: map[string]bool{"ok": true}}
}

func (f *Captcha) Verify(_ context.Context, token, _ string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls++
	if f.Err != nil {
		return false, f.Err
	}
	return f.Valid[token], nil
}

// OTPHMACKey 是测试用的验证码 HMAC 密钥（32 字节）。
const OTPHMACKey = "test-otp-hmac-key-0123456789abcdef"
