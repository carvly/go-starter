package domaintest

import (
	"context"
	"testing"
	"time"
	"uuid"

	"app.local/internal/modules/user/domain"
)

// RunVerificationCodeRepositoryContract 是 domain.VerificationCodeRepository 的行为契约。锁的互斥和事务回滚只在 Postgres
// 集成测试里验收，这里只验证单个调用的语义。
func RunVerificationCodeRepositoryContract(t *testing.T, newRepo func(t *testing.T) domain.VerificationCodeRepository) {
	ctx := context.Background()
	login := domain.CodeChallenge{Channel: domain.OTPChannelSMS, Target: "+8613800000001", Purpose: domain.OTPPurposeLogin}
	issue := func(t *testing.T, repo domain.VerificationCodeRepository, c domain.CodeChallenge, hmac string, ttl time.Duration) *domain.VerificationCode {
		t.Helper()
		v := &domain.VerificationCode{ID: uuid.NewV7().String(), Challenge: c, CodeHMAC: hmac}
		if err := repo.Lock(ctx, c); err != nil {
			t.Fatal(err)
		}
		if err := repo.Replace(ctx, v, ttl); err != nil {
			t.Fatal(err)
		}
		if v.CreatedAt.IsZero() || !v.ExpiresAt.After(v.CreatedAt.Add(ttl-time.Second)) {
			t.Fatalf("Replace 没有回填时间：created_at=%v expires_at=%v", v.CreatedAt, v.ExpiresAt)
		}
		return v
	}
	consume := func(t *testing.T, repo domain.VerificationCodeRepository, c domain.CodeChallenge, hmac string) bool {
		t.Helper()
		ok, err := repo.ConsumeLatest(ctx, c, hmac, 5)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	t.Run("ResendAfter 按最新一行的发码时间计算冷却", func(t *testing.T) {
		repo := newRepo(t)
		if d, err := repo.ResendAfter(ctx, login, time.Hour); err != nil || d != 0 {
			t.Fatalf("没有码时 ResendAfter = %v, %v, want 0", d, err)
		}
		issue(t, repo, login, "h1", 5*time.Minute)
		d, err := repo.ResendAfter(ctx, login, time.Hour)
		if err != nil || d <= 59*time.Minute || d > time.Hour {
			t.Fatalf("刚发码 ResendAfter(1h) = %v, %v, want 接近 1h", d, err)
		}
		if d, err := repo.ResendAfter(ctx, login, 0); err != nil || d != 0 {
			t.Fatalf("冷却已过 ResendAfter = %v, %v, want 0", d, err)
		}
		other := login
		other.Target = "+8613800000002"
		if d, err := repo.ResendAfter(ctx, other, time.Hour); err != nil || d != 0 {
			t.Fatalf("别的号码 ResendAfter = %v, %v, want 0", d, err)
		}
	})

	t.Run("ConsumeLatest：答错计次，正确的码只成功一次", func(t *testing.T) {
		repo := newRepo(t)
		issue(t, repo, login, "right", 5*time.Minute)
		if consume(t, repo, login, "wrong") {
			t.Fatal("错码不能通过")
		}
		if !consume(t, repo, login, "right") {
			t.Fatal("正确的码应该通过")
		}
		if consume(t, repo, login, "right") {
			t.Fatal("同一个码不能用第二次")
		}
	})

	t.Run("ConsumeLatest：答错达到上限后正确的码也失败", func(t *testing.T) {
		repo := newRepo(t)
		issue(t, repo, login, "right", 5*time.Minute)
		for range 5 {
			if consume(t, repo, login, "wrong") {
				t.Fatal("错码不能通过")
			}
		}
		if consume(t, repo, login, "right") {
			t.Fatal("5 次错误之后正确的码也不能通过")
		}
	})

	t.Run("新码作废旧码；最新一行失效后不回退到旧码", func(t *testing.T) {
		repo := newRepo(t)
		issue(t, repo, login, "old", 5*time.Minute)
		issue(t, repo, login, "new", 5*time.Minute)
		if consume(t, repo, login, "old") {
			t.Fatal("发了新码之后旧码不能通过")
		}
		if !consume(t, repo, login, "new") {
			t.Fatal("新码应该通过")
		}

		locked := newRepo(t)
		issue(t, locked, login, "old", 5*time.Minute)
		issue(t, locked, login, "new", 5*time.Minute)
		for range 5 {
			consume(t, locked, login, "wrong")
		}
		if consume(t, locked, login, "old") || consume(t, locked, login, "new") {
			t.Fatal("最新一行锁死后不能回退到旧码")
		}

		expired := newRepo(t)
		issue(t, expired, login, "old", 5*time.Minute)
		issue(t, expired, login, "new", -time.Second)
		if consume(t, expired, login, "new") || consume(t, expired, login, "old") {
			t.Fatal("最新一行过期后不能通过，也不能回退到旧码")
		}
	})

	t.Run("challenge 的每一项都参与定位：用途、账号、号码不同都不通过", func(t *testing.T) {
		repo := newRepo(t)
		bind := domain.CodeChallenge{UserID: uuid.NewV7().String(), Channel: domain.OTPChannelSMS, Target: login.Target, Purpose: domain.OTPPurposeBind}
		issue(t, repo, login, "h", 5*time.Minute)
		issue(t, repo, bind, "h", 5*time.Minute)
		others := []domain.CodeChallenge{
			{Channel: login.Channel, Target: login.Target, Purpose: domain.OTPPurposeReauth},
			{Channel: login.Channel, Target: "+8613800000009", Purpose: domain.OTPPurposeLogin},
			{UserID: uuid.NewV7().String(), Channel: bind.Channel, Target: bind.Target, Purpose: domain.OTPPurposeBind},
			{UserID: bind.UserID, Channel: bind.Channel, Target: bind.Target, Purpose: domain.OTPPurposeReauth},
		}
		for _, c := range others {
			if consume(t, repo, c, "h") {
				t.Errorf("%+v 不应该通过", c)
			}
		}
		if !consume(t, repo, bind, "h") || !consume(t, repo, login, "h") {
			t.Fatal("各自的 challenge 应该通过")
		}
	})

	t.Run("PurgeExpired 只删除过期的行", func(t *testing.T) {
		repo := newRepo(t)
		other := login
		other.Target = "+8613800000003"
		issue(t, repo, login, "gone", -time.Minute)
		issue(t, repo, other, "kept", 5*time.Minute)
		n, err := repo.PurgeExpired(ctx, time.Now())
		if err != nil || n != 1 {
			t.Fatalf("PurgeExpired = %d, %v, want 1", n, err)
		}
		if !consume(t, repo, other, "kept") {
			t.Fatal("没过期的码不能被删")
		}
	})
}

// RunVerificationCounterRepositoryContract 是 domain.VerificationCounterRepository 的行为契约。
func RunVerificationCounterRepositoryContract(t *testing.T, newRepo func(t *testing.T) domain.VerificationCounterRepository) {
	ctx := context.Background()
	start := time.Now().UTC().Truncate(time.Hour)
	allow := func(t *testing.T, repo domain.VerificationCounterRepository, key string, start time.Time, limit int64) bool {
		t.Helper()
		ok, err := repo.Allow(ctx, key, start, time.Hour, limit)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	t.Run("Allow 计到上限为止，键和窗口各自独立", func(t *testing.T) {
		repo := newRepo(t)
		for i := range 3 {
			if !allow(t, repo, "k", start, 3) {
				t.Fatalf("第 %d 次应该放行", i+1)
			}
		}
		if allow(t, repo, "k", start, 3) {
			t.Fatal("达到上限后不能放行")
		}
		if !allow(t, repo, "other", start, 3) {
			t.Fatal("别的键不受影响")
		}
		if !allow(t, repo, "k", start.Add(time.Hour), 3) {
			t.Fatal("下一个窗口重新计数")
		}
		if allow(t, repo, "zero", start, 0) {
			t.Fatal("上限为 0 时不能放行")
		}
	})

	t.Run("PurgeExpired 删除窗口已结束的行", func(t *testing.T) {
		repo := newRepo(t)
		old := start.Add(-2 * time.Hour)
		allow(t, repo, "k", old, 1)
		allow(t, repo, "k", start, 1)
		n, err := repo.PurgeExpired(ctx, start)
		if err != nil || n != 1 {
			t.Fatalf("PurgeExpired = %d, %v, want 1", n, err)
		}
		if allow(t, repo, "k", start, 1) {
			t.Fatal("当前窗口的计数不能被删")
		}
	})
}
