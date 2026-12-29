package domain_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"app.local/internal/kit/errs"
	"app.local/internal/modules/user/domain"
	"app.local/internal/modules/user/domain/domaintest"
)

const phoneA, phoneB = "+8613800000001", "+8613800000002"

type otpEnv struct {
	svc     *domain.Service
	fakes   *domaintest.Fakes
	sender  *domaintest.CodeSender
	captcha *domaintest.Captcha
	clock   time.Time
}

// newOTPService 组装启用了验证码的 Service；验证码仓库的时间由 env.advance 控制。
func newOTPService(t *testing.T, budget int64) *otpEnv {
	t.Helper()
	svc, fakes := newAccountService()
	env := &otpEnv{svc: svc, fakes: fakes, sender: &domaintest.CodeSender{}, captcha: domaintest.PassingCaptcha(), clock: time.Now()}
	fakes.Codes.Now = func() time.Time { return env.clock }
	svc.EnableOTP(domain.OTP{Sender: env.sender, Captcha: env.captcha, HMACKey: []byte(domaintest.OTPHMACKey), SMSDailyBudget: budget})
	return env
}

func (e *otpEnv) advance(d time.Duration) { e.clock = e.clock.Add(d) }

// loginCode 发一条登录码并返回明文。
func (e *otpEnv) loginCode(t *testing.T, phone string) string {
	t.Helper()
	if _, err := e.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, phone, "ok", "203.0.113.1"); err != nil {
		t.Fatal(err)
	}
	return e.sender.Last(t).Code
}

func (e *otpEnv) login(t *testing.T, phone string) *domain.IssuedSession {
	t.Helper()
	code := e.loginCode(t, phone)
	e.advance(time.Minute)
	tokens, err := e.svc.LoginWithCode(t.Context(), domain.LoginClient{Client: domain.ClientWeb, IP: "203.0.113.1"}, domain.OTPChannelSMS, phone, code)
	if err != nil {
		t.Fatal(err)
	}
	return tokens
}

func wrongCode(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

func TestOTP_DisabledWithoutEnableOTP(t *testing.T) {
	svc, _ := newAccountService()
	ctx := t.Context()
	_, err1 := svc.SendLoginCode(ctx, domain.OTPChannelSMS, phoneA, "ok", "ip")
	_, err2 := svc.LoginWithCode(ctx, domain.LoginClient{}, domain.OTPChannelSMS, phoneA, "123456")
	_, err3 := svc.SendBindCode(ctx, "u", domain.OTPChannelSMS, phoneA, "ok", "ip")
	_, err4 := svc.BindWithCode(ctx, "sid", "u", domain.OTPChannelSMS, phoneA, "123456")
	_, err5 := svc.SendReauthCode(ctx, "u", "ok", "ip")
	err6 := svc.ReauthenticateWithCode(ctx, "sid", "u", "123456")
	for i, err := range []error{err1, err2, err3, err4, err5, err6} {
		if !errors.Is(err, domain.ErrOTPUnavailable) {
			t.Errorf("操作 %d error = %v, want ErrOTPUnavailable", i+1, err)
		}
	}
}

func TestEnableOTP_RejectsIncompleteSetup(t *testing.T) {
	ok := domain.OTP{Sender: &domaintest.CodeSender{}, Captcha: domaintest.PassingCaptcha(), HMACKey: []byte(domaintest.OTPHMACKey), SMSDailyBudget: 1}
	cases := map[string]func(o *domain.OTP){
		"缺 sender":  func(o *domain.OTP) { o.Sender = nil },
		"缺 captcha": func(o *domain.OTP) { o.Captcha = nil },
		"密钥太短":      func(o *domain.OTP) { o.HMACKey = []byte("short") },
		"预算为 0":     func(o *domain.OTP) { o.SMSDailyBudget = 0 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			svc, _ := newAccountService()
			o := ok
			mutate(&o)
			defer func() {
				if recover() == nil {
					t.Fatal("应该 panic")
				}
			}()
			svc.EnableOTP(o)
		})
	}
	t.Run("重复启用", func(t *testing.T) {
		svc, _ := newAccountService()
		svc.EnableOTP(ok)
		defer func() {
			if recover() == nil {
				t.Fatal("应该 panic")
			}
		}()
		svc.EnableOTP(ok)
	})
}

func TestSendLoginCode_StoresOnlyHMACAndSendsSixDigits(t *testing.T) {
	env := newOTPService(t, 100)
	sent, err := env.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, phoneA, "ok", "203.0.113.1")
	if err != nil {
		t.Fatal(err)
	}
	if sent.ExpiresIn != 5*time.Minute || sent.ResendAfter != time.Minute {
		t.Errorf("sent = %+v", sent)
	}
	msg := env.sender.Last(t)
	if msg.Target != phoneA || msg.Purpose != domain.OTPPurposeLogin || msg.Channel != domain.OTPChannelSMS || len(msg.Code) != 6 {
		t.Fatalf("msg = %+v", msg)
	}
	rows := env.fakes.Codes.All()
	if len(rows) != 1 {
		t.Fatalf("验证码行数 = %d", len(rows))
	}
	if rows[0].CodeHMAC == "" || strings.Contains(rows[0].CodeHMAC, msg.Code) || rows[0].Challenge.UserID != "" {
		t.Errorf("验证码行 = %+v，不能存明文，login 的 user_id 为空", rows[0])
	}
	if len(env.fakes.Codes.Locks) != 1 {
		t.Errorf("发码前没有加 challenge 锁：%v", env.fakes.Codes.Locks)
	}
}

func TestSendLoginCode_RejectsInvalidTarget(t *testing.T) {
	env := newOTPService(t, 100)
	for _, target := range []string{"13800000000", "+0138000000", "+86 13800000000", "+861", "+8613800000000000"} {
		if _, err := env.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, target, "ok", "ip"); !errors.Is(err, domain.ErrPhoneInvalid) {
			t.Errorf("target %q error = %v, want ErrPhoneInvalid", target, err)
		}
	}
	if _, err := env.svc.SendLoginCode(t.Context(), "email", "a@example.com", "ok", "ip"); !errors.Is(err, domain.ErrOTPChannelInvalid) {
		t.Errorf("channel email error = %v, want ErrOTPChannelInvalid", err)
	}
	if env.sender.Count() != 0 || env.captcha.Calls != 0 {
		t.Error("参数不合法时不应调用人机验证或发送")
	}
}

// 冷却中的请求不消耗人机验证凭证和配额；冷却过后可以再发，并作废旧码。
func TestSendLoginCode_ResendCooldown(t *testing.T) {
	env := newOTPService(t, 100)
	first := env.loginCode(t, phoneA)
	env.advance(30 * time.Second)
	_, err := env.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, phoneA, "ok", "ip")
	e, ok := errs.As(err)
	if !errors.Is(err, domain.ErrOTPSendLimited) || !ok || e.RetryAfter <= 29*time.Second || e.RetryAfter > 30*time.Second {
		t.Fatalf("冷却中 error = %v (%+v), want otp_send_limited，约 30 秒后重试", err, e)
	}
	if env.captcha.Calls != 1 {
		t.Errorf("冷却中不应调用人机验证，调用了 %d 次", env.captcha.Calls)
	}
	if _, err := env.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, phoneB, "ok", "ip"); err != nil {
		t.Fatalf("别的号码不受冷却影响：%v", err)
	}
	env.advance(30 * time.Second)
	second := env.loginCode(t, phoneA)
	if _, err := env.svc.LoginWithCode(t.Context(), domain.LoginClient{Client: domain.ClientWeb}, domain.OTPChannelSMS, phoneA, first); first != second && !errors.Is(err, domain.ErrLoginFailed) {
		t.Errorf("发了新码之后旧码 error = %v, want ErrLoginFailed", err)
	}
}

func TestSendLoginCode_Captcha(t *testing.T) {
	env := newOTPService(t, 100)
	if _, err := env.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, phoneA, "bad", "ip"); !errors.Is(err, domain.ErrCaptchaInvalid) {
		t.Errorf("凭证没通过 error = %v, want ErrCaptchaInvalid", err)
	}
	env.captcha.Err = errors.New("vendor down")
	if _, err := env.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, phoneA, "ok", "ip"); !errors.Is(err, domain.ErrCaptchaUnavailable) {
		t.Errorf("供应商不可用 error = %v, want ErrCaptchaUnavailable", err)
	}
	if env.sender.Count() != 0 || len(env.fakes.Codes.All()) != 0 {
		t.Error("人机验证不通过时不能建码或发送")
	}
}

// 发送失败不回滚：码已建好、配额已扣，超时不能证明供应商没有发出短信。
func TestSendLoginCode_SendFailureKeepsCodeAndQuota(t *testing.T) {
	env := newOTPService(t, 100)
	env.sender.Err = errors.New("vendor timeout")
	if _, err := env.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, phoneA, "ok", "ip"); !errors.Is(err, domain.ErrOTPSendFailed) {
		t.Fatalf("error = %v, want ErrOTPSendFailed", err)
	}
	if len(env.fakes.Codes.All()) != 1 {
		t.Error("发送失败时码要保留")
	}
	day := time.Now().UTC().Truncate(24 * time.Hour)
	if got := env.fakes.Counters.Count("otp:budget:sms", day); got != 1 {
		t.Errorf("全站预算计数 = %d, want 1", got)
	}
	if _, err := env.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, phoneA, "ok", "ip"); !errors.Is(err, domain.ErrOTPSendLimited) {
		t.Errorf("发送失败后仍有冷却：error = %v", err)
	}
}

func TestSendLoginCode_TargetDailyLimit(t *testing.T) {
	env := newOTPService(t, 1000)
	for i := range 10 {
		if _, err := env.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, phoneA, "ok", "203.0.113."+string(rune('a'+i))); err != nil {
			t.Fatalf("第 %d 条：%v", i+1, err)
		}
		env.advance(time.Minute)
	}
	_, err := env.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, phoneA, "ok", "203.0.113.99")
	if e, ok := errs.As(err); !errors.Is(err, domain.ErrOTPSendLimited) || !ok || e.RetryAfter <= 0 || e.RetryAfter > 24*time.Hour {
		t.Fatalf("第 11 条 error = %v, want otp_send_limited，带到窗口结束的等待时间", err)
	}
}

func TestSendLoginCode_IPHourlyLimit(t *testing.T) {
	env := newOTPService(t, 1000)
	for i := range 20 {
		if _, err := env.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, "+86138000001"+string(rune('0'+i/10))+string(rune('0'+i%10)), "ok", "203.0.113.7"); err != nil {
			t.Fatalf("第 %d 条：%v", i+1, err)
		}
	}
	if _, err := env.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, "+8613800000999", "ok", "203.0.113.7"); !errors.Is(err, domain.ErrOTPSendLimited) {
		t.Fatalf("同一 IP 第 21 条 error = %v, want otp_send_limited", err)
	}
	if _, err := env.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, "+8613800000999", "ok", "203.0.113.8"); err != nil {
		t.Fatalf("别的 IP 不受影响：%v", err)
	}
}

func TestSendLoginCode_DailyBudget(t *testing.T) {
	env := newOTPService(t, 2)
	env.loginCode(t, phoneA)
	env.loginCode(t, phoneB)
	if _, err := env.svc.SendLoginCode(t.Context(), domain.OTPChannelSMS, "+8613800000003", "ok", "ip"); !errors.Is(err, domain.ErrOTPUnavailable) {
		t.Fatalf("预算用完 error = %v, want ErrOTPUnavailable", err)
	}
	if env.sender.Count() != 2 {
		t.Errorf("预算用完后不能再发：发了 %d 条", env.sender.Count())
	}
}

func TestLoginWithCode_CreatesAndReturnsToSameAccount(t *testing.T) {
	env := newOTPService(t, 100)
	first := env.login(t, phoneA)
	if got := first.Session.AMR; len(got) != 1 || got[0] != domain.AMROTPSMS {
		t.Errorf("amr = %v, want [otp_sms]", got)
	}
	user, err := env.fakes.Users.GetByID(t.Context(), first.Session.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if !defaultNamePattern.MatchString(user.DisplayName) || user.SignupClient != domain.ClientWeb {
		t.Errorf("user = %+v", user)
	}
	idns, err := env.fakes.Identities.ListByUser(t.Context(), user.ID)
	if err != nil || len(idns) != 1 || idns[0].Provider != domain.ProviderPhone || idns[0].Subject != phoneA {
		t.Fatalf("identities = %+v, %v", idns, err)
	}
	env.advance(time.Minute)
	if again := env.login(t, phoneA); again.Session.UserID != user.ID {
		t.Errorf("同一号码再次登录到了别的账号：%s != %s", again.Session.UserID, user.ID)
	}
}

func TestLoginWithCode_CodeRules(t *testing.T) {
	env := newOTPService(t, 100)
	lc := domain.LoginClient{Client: domain.ClientWeb}
	code := env.loginCode(t, phoneA)
	login := func(phone, code string) error {
		_, err := env.svc.LoginWithCode(t.Context(), lc, domain.OTPChannelSMS, phone, code)
		return err
	}
	if err := login(phoneB, code); !errors.Is(err, domain.ErrLoginFailed) {
		t.Errorf("换号码 error = %v, want ErrLoginFailed", err)
	}
	if err := login(phoneA, wrongCode(code)); !errors.Is(err, domain.ErrLoginFailed) {
		t.Errorf("错码 error = %v, want ErrLoginFailed", err)
	}
	if err := login(phoneA, code); err != nil {
		t.Fatalf("正确的码：%v", err)
	}
	if err := login(phoneA, code); !errors.Is(err, domain.ErrLoginFailed) {
		t.Errorf("同一个码第二次 error = %v, want ErrLoginFailed", err)
	}

	env.advance(time.Minute)
	code = env.loginCode(t, phoneA)
	for range 5 {
		_ = login(phoneA, wrongCode(code))
	}
	if err := login(phoneA, code); !errors.Is(err, domain.ErrLoginFailed) {
		t.Errorf("5 次错误之后 error = %v, want ErrLoginFailed", err)
	}

	env.advance(time.Minute)
	code = env.loginCode(t, phoneA)
	env.advance(5 * time.Minute)
	if err := login(phoneA, code); !errors.Is(err, domain.ErrLoginFailed) {
		t.Errorf("过期 error = %v, want ErrLoginFailed", err)
	}
}

// 正确的码独立提交：账号停用导致登录失败后，同一个码也不能再用。
func TestLoginWithCode_DisabledAccountConsumesCode(t *testing.T) {
	env := newOTPService(t, 100)
	tokens := env.login(t, phoneA)
	if _, err := env.svc.Disable(t.Context(), tokens.Session.UserID); err != nil {
		t.Fatal(err)
	}
	env.advance(time.Minute)
	code := env.loginCode(t, phoneA)
	lc := domain.LoginClient{Client: domain.ClientWeb}
	if _, err := env.svc.LoginWithCode(t.Context(), lc, domain.OTPChannelSMS, phoneA, code); !errors.Is(err, domain.ErrAccountUnavailable) {
		t.Fatalf("停用账号 error = %v, want ErrAccountUnavailable", err)
	}
	if _, err := env.svc.Enable(t.Context(), tokens.Session.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.LoginWithCode(t.Context(), lc, domain.OTPChannelSMS, phoneA, code); !errors.Is(err, domain.ErrLoginFailed) {
		t.Errorf("用过的码 error = %v, want ErrLoginFailed", err)
	}
}

func TestLoginWithCode_AfterDeleteRegistersNewAccount(t *testing.T) {
	env := newOTPService(t, 100)
	first := env.login(t, phoneA)
	if err := env.svc.DeleteMe(t.Context(), first.Session.UserID, nil); err != nil {
		t.Fatal(err)
	}
	env.advance(time.Minute)
	second := env.login(t, phoneA)
	if second.Session.UserID == first.Session.UserID {
		t.Fatal("注销后同一号码应该注册新账号")
	}
}

// wechatUser 用微信登录建一个账号，返回它的会话。
func (e *otpEnv) wechatUser(t *testing.T, subject string) *domain.Session {
	t.Helper()
	tokens, err := e.svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram}, wechatIdentity(subject))
	if err != nil {
		t.Fatal(err)
	}
	return &tokens.Session
}

func (e *otpEnv) bindCode(t *testing.T, userID, phone string) string {
	t.Helper()
	if _, err := e.svc.SendBindCode(t.Context(), userID, domain.OTPChannelSMS, phone, "ok", "ip"); err != nil {
		t.Fatal(err)
	}
	return e.sender.Last(t).Code
}

func TestBindWithCode_BindRebindAndConflicts(t *testing.T) {
	env := newOTPService(t, 100)
	ctx := t.Context()
	sess := env.wechatUser(t, "wx-1")
	code := env.bindCode(t, sess.UserID, phoneA)
	if _, err := env.svc.LoginWithCode(ctx, domain.LoginClient{Client: domain.ClientWeb}, domain.OTPChannelSMS, phoneA, code); !errors.Is(err, domain.ErrLoginFailed) {
		t.Errorf("绑定码不能用来登录：%v", err)
	}
	other := env.wechatUser(t, "wx-other")
	if _, err := env.svc.BindWithCode(ctx, other.ID, other.UserID, domain.OTPChannelSMS, phoneA, code); !errors.Is(err, domain.ErrOTPInvalid) {
		t.Errorf("别的账号用这个码 error = %v, want ErrOTPInvalid", err)
	}
	bound, err := env.svc.BindWithCode(ctx, sess.ID, sess.UserID, domain.OTPChannelSMS, phoneA, code)
	if err != nil {
		t.Fatal(err)
	}
	if bound.Provider != domain.ProviderPhone || bound.Subject != phoneA || bound.UserID != sess.UserID {
		t.Fatalf("bound = %+v", bound)
	}

	// 号码已绑定其它账号：验证码通过之后才返回冲突。
	env.advance(time.Minute)
	code = env.bindCode(t, other.UserID, phoneA)
	if _, err := env.svc.BindWithCode(ctx, other.ID, other.UserID, domain.OTPChannelSMS, phoneA, code); !errors.Is(err, domain.ErrAlreadyBound) {
		t.Errorf("号码被占用 error = %v, want ErrAlreadyBound", err)
	}

	// 换绑：用旧号码登录的其它会话被吊销，当前会话保留并指向新号码。
	env.advance(time.Minute)
	phoneSession := env.login(t, phoneA)
	if phoneSession.Session.UserID != sess.UserID {
		t.Fatal("绑定后用号码登录应该回到同一账号")
	}
	env.advance(time.Minute)
	code = env.bindCode(t, sess.UserID, phoneB)
	rebound, err := env.svc.BindWithCode(ctx, phoneSession.Session.ID, sess.UserID, domain.OTPChannelSMS, phoneB, code)
	if err != nil {
		t.Fatal(err)
	}
	idns, _ := env.fakes.Identities.ListByUser(ctx, sess.UserID)
	if len(idns) != 2 {
		t.Fatalf("换绑后登录方式 = %+v, want 微信 + 新号码", idns)
	}
	cur, err := env.fakes.Sessions.Get(ctx, phoneSession.Session.ID)
	if err != nil || cur.RevokedAt != nil || cur.LoginIdentityID == nil || *cur.LoginIdentityID != rebound.ID {
		t.Errorf("当前会话 = %+v, %v，应保留并指向新号码", cur, err)
	}
	if _, err := env.fakes.Identities.GetByProviderSubject(ctx, domain.ProviderPhone, phoneA); !errors.Is(err, domain.ErrIdentityNotFound) {
		t.Errorf("换绑后旧号码还在：%v", err)
	}
}

func TestBindWithCode_DisabledAccount(t *testing.T) {
	env := newOTPService(t, 100)
	sess := env.wechatUser(t, "wx-1")
	code := env.bindCode(t, sess.UserID, phoneA)
	if _, err := env.fakes.Users.Disable(t.Context(), sess.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.BindWithCode(t.Context(), sess.ID, sess.UserID, domain.OTPChannelSMS, phoneA, code); !errors.Is(err, domain.ErrInvalidToken) &&
		!errors.Is(err, domain.ErrAccountUnavailable) {
		t.Errorf("停用账号绑定 error = %v", err)
	}
	if _, err := env.fakes.Identities.GetByProviderSubject(t.Context(), domain.ProviderPhone, phoneA); !errors.Is(err, domain.ErrIdentityNotFound) {
		t.Error("停用账号不能新增登录方式")
	}
}

func TestReauthenticateWithCode(t *testing.T) {
	env := newOTPService(t, 100)
	ctx := t.Context()
	sess := env.wechatUser(t, "wx-1")
	if _, err := env.svc.SendReauthCode(ctx, sess.UserID, "ok", "ip"); !errors.Is(err, domain.ErrIdentityNotFound) {
		t.Fatalf("没有手机号 error = %v, want ErrIdentityNotFound", err)
	}
	// 没有手机号时微信重新验证仍可用。
	if err := env.svc.Reauthenticate(ctx, sess.ID, wechatIdentity("wx-1")); err != nil {
		t.Fatalf("没有手机号时微信重新验证：%v", err)
	}

	code := env.bindCode(t, sess.UserID, phoneA)
	if _, err := env.svc.BindWithCode(ctx, sess.ID, sess.UserID, domain.OTPChannelSMS, phoneA, code); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.Reauthenticate(ctx, sess.ID, wechatIdentity("wx-1")); !errors.Is(err, domain.ErrReauthMethodUnavailable) {
		t.Fatalf("有手机号后微信重新验证 error = %v, want ErrReauthMethodUnavailable", err)
	}

	env.advance(time.Minute)
	if _, err := env.svc.SendReauthCode(ctx, sess.UserID, "ok", "ip"); err != nil {
		t.Fatal(err)
	}
	msg := env.sender.Last(t)
	if msg.Target != phoneA || msg.Purpose != domain.OTPPurposeReauth {
		t.Fatalf("重新验证码发到了 %+v，应该发到账号已绑定的号码", msg)
	}
	other := env.wechatUser(t, "wx-other")
	if err := env.svc.ReauthenticateWithCode(ctx, other.ID, other.UserID, msg.Code); !errors.Is(err, domain.ErrIdentityNotFound) {
		t.Errorf("别的账号（没有手机号）error = %v", err)
	}
	if err := env.svc.ReauthenticateWithCode(ctx, sess.ID, sess.UserID, wrongCode(msg.Code)); !errors.Is(err, domain.ErrOTPInvalid) {
		t.Errorf("错码 error = %v, want ErrOTPInvalid", err)
	}
	before, _ := env.fakes.Sessions.Get(ctx, sess.ID)
	if err := env.svc.ReauthenticateWithCode(ctx, sess.ID, sess.UserID, msg.Code); err != nil {
		t.Fatal(err)
	}
	after, _ := env.fakes.Sessions.Get(ctx, sess.ID)
	if after.AMR[len(after.AMR)-1] != domain.AMROTPSMS || !after.AuthTime.After(before.AuthTime) {
		t.Errorf("重新验证后 amr = %v auth_time %v -> %v", after.AMR, before.AuthTime, after.AuthTime)
	}
}

// 登录码、绑定码不能用来重新验证。
func TestReauthenticateWithCode_OtherPurposesRejected(t *testing.T) {
	env := newOTPService(t, 100)
	tokens := env.login(t, phoneA)
	sess := tokens.Session
	env.advance(time.Minute)
	loginCode := env.loginCode(t, phoneA)
	if err := env.svc.ReauthenticateWithCode(t.Context(), sess.ID, sess.UserID, loginCode); !errors.Is(err, domain.ErrOTPInvalid) {
		t.Errorf("登录码 error = %v, want ErrOTPInvalid", err)
	}
	bindCode := env.bindCode(t, sess.UserID, phoneA)
	if err := env.svc.ReauthenticateWithCode(t.Context(), sess.ID, sess.UserID, bindCode); !errors.Is(err, domain.ErrOTPInvalid) {
		t.Errorf("绑定码 error = %v, want ErrOTPInvalid", err)
	}
}

func TestUnbindIdentity_PhoneAndLastIdentity(t *testing.T) {
	env := newOTPService(t, 100)
	ctx := t.Context()
	sess := env.wechatUser(t, "wx-1")
	code := env.bindCode(t, sess.UserID, phoneA)
	phone, err := env.svc.BindWithCode(ctx, sess.ID, sess.UserID, domain.OTPChannelSMS, phoneA, code)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.svc.UnbindIdentity(ctx, sess.UserID, phone.ID, sess.ID); err != nil {
		t.Fatal(err)
	}
	idns, _ := env.fakes.Identities.ListByUser(ctx, sess.UserID)
	if len(idns) != 1 || idns[0].Provider != domain.ProviderWeChat {
		t.Fatalf("解绑手机号后 = %+v", idns)
	}
	if err := env.svc.UnbindIdentity(ctx, sess.UserID, idns[0].ID, sess.ID); !errors.Is(err, domain.ErrLastIdentity) {
		t.Errorf("解绑最后一种 error = %v, want ErrLastIdentity", err)
	}
}

func TestUnbindIdentity_InactiveAccountRejected(t *testing.T) {
	svc, fakes := newAccountService()
	tokens, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeb}, wechatIdentity("wx-1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fakes.Users.Disable(t.Context(), tokens.Session.UserID); err != nil {
		t.Fatal(err)
	}
	if err := svc.UnbindIdentity(t.Context(), tokens.Session.UserID, *tokens.Session.LoginIdentityID, tokens.Session.ID); !errors.Is(err, domain.ErrAccountUnavailable) {
		t.Errorf("停用账号解绑 error = %v, want ErrAccountUnavailable", err)
	}
}

func TestPurgeExpired_IncludesVerificationRows(t *testing.T) {
	env := newOTPService(t, 100)
	env.clock = time.Now().Add(-10 * time.Minute) // 码在 5 分钟前已经过期
	env.loginCode(t, phoneA)
	r, err := env.svc.PurgeExpired(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if r.VerificationCodes != 1 || r.VerificationCounters != 0 {
		t.Errorf("PurgeExpired = %+v, want 删除 1 条验证码，计数窗口还没结束", r)
	}
}
