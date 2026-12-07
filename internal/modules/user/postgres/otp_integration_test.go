//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"app.local/internal/modules/user"
	"app.local/internal/modules/user/domain"
	"app.local/internal/modules/user/domain/domaintest"
	"app.local/internal/modules/user/postgres"
	"app.local/internal/platform/dbtx"
	"app.local/internal/platform/postgres/pgtest"
)

// 验证码的并发、事务回滚和锁的语义只能在真实 Postgres 上验收（内存 fake 不模拟事务）。

const otpPhone = "+8613800000001"

func newOTPPostgresService(t *testing.T, budget int64) (*dbtx.Handle, *domain.Service, *domaintest.CodeSender) {
	t.Helper()
	handle := pgtest.Handle(t, user.Migrations)
	svc := newPostgresService(handle, nil)
	sender := &domaintest.CodeSender{}
	svc.EnableOTP(domain.OTP{Sender: sender, Captcha: domaintest.PassingCaptcha(), HMACKey: []byte(domaintest.OTPHMACKey), SMSDailyBudget: budget})
	return handle, svc, sender
}

func countRows(t *testing.T, handle *dbtx.Handle, query string, args ...any) int {
	t.Helper()
	var n int
	if err := handle.Resolve(context.Background()).QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// 同一号码并发发码：challenge 锁让它们排队，锁内复核冷却，只提交一条码、只发一条短信。
func TestSendCode_ConcurrentSameTargetSendsOnce(t *testing.T) {
	handle, svc, sender := newOTPPostgresService(t, 100)
	const n = 8
	var wg sync.WaitGroup
	results := make(chan error, n)
	for range n {
		wg.Go(func() {
			_, err := svc.SendLoginCode(context.Background(), domain.OTPChannelSMS, otpPhone, "ok", "203.0.113.1")
			results <- err
		})
	}
	wg.Wait()
	close(results)
	ok := 0
	for err := range results {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, domain.ErrOTPSendLimited):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 || sender.Count() != 1 {
		t.Fatalf("成功 %d 次、发出 %d 条，want 各 1", ok, sender.Count())
	}
	if got := countRows(t, handle, `SELECT count(*) FROM verification_codes`); got != 1 {
		t.Errorf("验证码行数 = %d, want 1", got)
	}
	if got := countRows(t, handle, `SELECT COALESCE(max(count), 0) FROM verification_counters WHERE key LIKE 'otp:ip:%'`); got != 1 {
		t.Errorf("IP 计数 = %d, want 1（被冷却挡下的请求不扣配额）", got)
	}
}

// 后面的配额用完时整个发码事务回滚，前面已经扣掉的配额一起撤销，也不留下验证码。
func TestSendCode_QuotaDenialRollsBackEarlierCounters(t *testing.T) {
	handle, svc, _ := newOTPPostgresService(t, 1)
	if _, err := svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, otpPhone, "ok", "203.0.113.1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, "+8613800000002", "ok", "203.0.113.1"); !errors.Is(err, domain.ErrOTPUnavailable) {
		t.Fatalf("预算用完 error = %v, want ErrOTPUnavailable", err)
	}
	if got := countRows(t, handle, `SELECT count FROM verification_counters WHERE key = 'otp:ip:203.0.113.1'`); got != 1 {
		t.Errorf("IP 计数 = %d, want 1（被预算拒绝的那次要回滚）", got)
	}
	if got := countRows(t, handle, `SELECT count(*) FROM verification_counters WHERE key LIKE 'otp:target:%'`); got != 1 {
		t.Errorf("号码计数行 = %d, want 1", got)
	}
	if got := countRows(t, handle, `SELECT count(*) FROM verification_codes`); got != 1 {
		t.Errorf("验证码行数 = %d, want 1", got)
	}
}

// 正确的码和一批错码并发提交：attempts 不超过上限，正确的码最多成功一次；之后再提交正确的码也失败。
func TestConsumeLatest_ConcurrentSubmissions(t *testing.T) {
	handle := pgtest.Handle(t, user.Migrations)
	repo := postgres.NewVerificationCodeRepository(handle)
	c := domain.CodeChallenge{Channel: domain.OTPChannelSMS, Target: otpPhone, Purpose: domain.OTPPurposeLogin}
	if err := repo.Replace(t.Context(), &domain.VerificationCode{ID: "0199f1a2-0000-7000-8000-0000000000c1", Challenge: c, CodeHMAC: "right"}, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	successes := 0
	for i := range 12 {
		wg.Go(func() {
			h := "wrong"
			if i%4 == 0 {
				h = "right"
			}
			ok, err := repo.ConsumeLatest(context.Background(), c, h, 5)
			if err != nil {
				t.Error(err)
			}
			if ok {
				mu.Lock()
				successes++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if successes > 1 {
		t.Fatalf("正确的码成功了 %d 次", successes)
	}
	if got := countRows(t, handle, `SELECT attempts FROM verification_codes`); got > 5 {
		t.Errorf("attempts = %d, 不能超过 5", got)
	}
	if ok, err := repo.ConsumeLatest(t.Context(), c, "right", 5); err != nil || ok {
		t.Errorf("事后再提交正确的码 = %v, %v, want false", ok, err)
	}
}

// awaitLockWait 最多等 2 秒，直到有别的连接在等锁。等不到时直接返回、让外层事务照常提交，由随后的断言报出
// 没有串行化的后果；不在事务回调里 t.Fatal，那样事务不会结束，测试会挂在清理上。
func awaitLockWait(handle *dbtx.Handle) {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		if err := handle.Resolve(context.Background()).QueryRow(context.Background(),
			`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()`).Scan(&n); err == nil && n > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type raceEnv struct {
	handle *dbtx.Handle
	svc    *domain.Service
	sender *domaintest.CodeSender
	sess   *domain.Session
}

// newRaceEnv 建一个微信账号和它的会话。
func newRaceEnv(t *testing.T) *raceEnv {
	t.Helper()
	handle, svc, sender := newOTPPostgresService(t, 100)
	tokens, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeb, IP: "203.0.113.1"},
		domain.ExternalIdentity{Provider: domain.ProviderWeChat, Subject: "wx-race"})
	if err != nil {
		t.Fatal(err)
	}
	return &raceEnv{handle: handle, svc: svc, sender: sender, sess: &tokens.Session}
}

func (e *raceEnv) identities(t *testing.T) int {
	t.Helper()
	return countRows(t, e.handle, `SELECT count(*) FROM user_identities WHERE user_id = $1`, e.sess.UserID)
}

// 注销先拿到用户行锁、绑定后到：绑定等注销提交后看到账号已注销而失败，不在已注销账号下留下手机号，原号码可以重新注册。
func TestBindWithCode_WaitsForConcurrentDelete(t *testing.T) {
	e := newRaceEnv(t)
	if _, err := e.svc.SendBindCode(t.Context(), e.sess.UserID, domain.OTPChannelSMS, otpPhone, "ok", "203.0.113.1"); err != nil {
		t.Fatal(err)
	}
	code := e.sender.Last(t).Code
	bound := make(chan error, 1)
	err := e.handle.Run(t.Context(), func(ctx context.Context) error {
		if err := e.svc.DeleteMe(ctx, e.sess.UserID, nil); err != nil {
			return err
		}
		go func() {
			_, err := e.svc.BindWithCode(context.Background(), e.sess.ID, e.sess.UserID, domain.OTPChannelSMS, otpPhone, code)
			bound <- err
		}()
		awaitLockWait(e.handle)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-bound; !errors.Is(err, domain.ErrAccountUnavailable) {
		t.Fatalf("注销之后的绑定 error = %v, want ErrAccountUnavailable", err)
	}
	if n := e.identities(t); n != 0 {
		t.Fatalf("已注销账号下还有 %d 个登录方式", n)
	}
	if _, err := e.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, otpPhone, "ok", "203.0.113.1"); err != nil {
		t.Fatal(err)
	}
	tokens, err := e.svc.LoginWithCode(t.Context(), domain.LoginClient{Client: domain.ClientWeb}, domain.OTPChannelSMS, otpPhone, e.sender.Last(t).Code)
	if err != nil || tokens.Session.UserID == e.sess.UserID {
		t.Fatalf("原号码重新注册 = %v, %v，want 新账号", tokens, err)
	}
}

// 绑定先拿到用户行锁、注销后到：注销等绑定提交后，连刚绑定的手机号一起删除。
func TestDeleteMe_WaitsForConcurrentBind(t *testing.T) {
	e := newRaceEnv(t)
	deleted := make(chan error, 1)
	err := e.handle.Run(t.Context(), func(ctx context.Context) error {
		if _, err := e.svc.BindIdentity(ctx, e.sess.ID, domain.ExternalIdentity{Provider: domain.ProviderPhone, Subject: otpPhone, AMR: domain.AMROTPSMS}); err != nil {
			return err
		}
		go func() { deleted <- e.svc.DeleteMe(context.Background(), e.sess.UserID, nil) }()
		awaitLockWait(e.handle)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	if n := e.identities(t); n != 0 {
		t.Fatalf("注销后还有 %d 个登录方式（并发绑定的手机号漏删）", n)
	}
}

// 同一账号并发解绑两种登录方式：用户行锁让它们排队，后到的看到只剩一种而被拒绝，账号不会没有登录方式。
func TestUnbindIdentity_ConcurrentKeepsLastIdentity(t *testing.T) {
	e := newRaceEnv(t)
	ctx := t.Context()
	if _, err := e.svc.BindIdentity(ctx, e.sess.ID, domain.ExternalIdentity{Provider: domain.ProviderPhone, Subject: otpPhone, AMR: domain.AMROTPSMS}); err != nil {
		t.Fatal(err)
	}
	identities := postgres.NewIdentityRepository(e.handle)
	phone, err := identities.GetByUserAndProvider(ctx, e.sess.UserID, domain.ProviderPhone)
	if err != nil {
		t.Fatal(err)
	}
	wechat, err := identities.GetByUserAndProvider(ctx, e.sess.UserID, domain.ProviderWeChat)
	if err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	err = e.handle.Run(ctx, func(ctx context.Context) error {
		if err := e.svc.UnbindIdentity(ctx, e.sess.UserID, phone.ID, e.sess.ID); err != nil {
			return err
		}
		go func() { second <- e.svc.UnbindIdentity(context.Background(), e.sess.UserID, wechat.ID, e.sess.ID) }()
		awaitLockWait(e.handle)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-second; !errors.Is(err, domain.ErrLastIdentity) {
		t.Fatalf("后到的解绑 error = %v, want ErrLastIdentity", err)
	}
	if n := e.identities(t); n != 1 {
		t.Fatalf("登录方式剩 %d 个, want 1", n)
	}
}
