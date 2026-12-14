package domain

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"time"
	"uuid"

	"app.local/internal/kit/secrand"
)

// ProviderPhone 是 user_identities.provider 的取值：手机号，subject 是 E.164 号码，只能由验证码流程创建。
const ProviderPhone = "phone"

// AMROTPSMS 是短信验证码登录、重新验证写进会话 amr 的值。它是验证方式，不是 provider。
const AMROTPSMS = "otp_sms"

// OTPChannelSMS 是验证码的发送方式（verification_codes.channel）：短信。
const OTPChannelSMS = "sms"

// OTPPurpose 是验证码的用途（verification_codes.purpose）：不同用途的码不能互用。
type OTPPurpose string

const (
	OTPPurposeLogin  OTPPurpose = "login"
	OTPPurposeBind   OTPPurpose = "bind"
	OTPPurposeReauth OTPPurpose = "reauth"
)

// 验证码的固定规则。发码配额会产生短信费，按号码、IP 和全站预算分别严格计数（全站预算由配置给出）。
const (
	otpCodeDigits     = 6
	otpCodeTTL        = 5 * time.Minute
	otpResendInterval = 60 * time.Second
	otpMaxAttempts    = 5

	otpTargetWindow = 24 * time.Hour
	otpTargetLimit  = 10
	otpIPWindow     = time.Hour
	otpIPLimit      = 20
	otpBudgetWindow = 24 * time.Hour
)

// minOTPHMACKeyBytes 是验证码 HMAC 密钥的最小长度：库泄露时 6 位码的摘要可以离线穷举，只有密钥不泄露才挡得住。
const minOTPHMACKeyBytes = 32

// CodeChallenge 定位一组验证码：发码、冷却和验码都按它找最新一行。login 的 UserID 为空；bind、reauth 是签发时的账号，
// 只有这个账号能消费。
type CodeChallenge struct {
	UserID  string
	Channel string
	Target  string
	Purpose OTPPurpose
}

// LockKey 是发码时串行化同一个 challenge 的锁名。
func (c CodeChallenge) LockKey() string {
	return "user:otp:" + string(c.Purpose) + ":" + c.UserID + ":" + c.Channel + ":" + c.Target
}

// VerificationCode 是一行验证码，只存 HMAC。
type VerificationCode struct {
	ID         string
	Challenge  CodeChallenge
	CodeHMAC   string
	Attempts   int
	ExpiresAt  time.Time
	ConsumedAt *time.Time
	CreatedAt  time.Time
}

// CodeMessage 是交给 CodeSender 的一条验证码。
type CodeMessage struct {
	Channel string
	Target  string
	Purpose OTPPurpose
	Code    string
	TTL     time.Duration
}

// CodeSent 是发码成功的结果：码的有效期和多久之后可以重新发送。
type CodeSent struct {
	ExpiresIn   time.Duration
	ResendAfter time.Duration
}

// OTP 是验证码能力的外部依赖和配置，由 user 模块装配：发送方来自配置的短信服务商，人机验证来自 SetCaptchaVerifier。
type OTP struct {
	Sender  CodeSender
	Captcha CaptchaVerifier
	// HMACKey 是验证码摘要的密钥（USER_OTP_HMAC_KEY），至少 32 字节。
	HMACKey []byte
	// SMSDailyBudget 是全站每个 UTC 日最多发出的短信条数（USER_SMS_DAILY_BUDGET）。
	SMSDailyBudget int64
}

// EnableOTP 在启动时启用验证码。只能调用一次；依赖缺失或配置不合法时 panic：这些是装配错误，不能留到请求时才暴露。
func (s *Service) EnableOTP(o OTP) {
	switch {
	case s.otp != nil:
		panic("user: EnableOTP: OTP is already enabled")
	case o.Sender == nil || o.Captcha == nil:
		panic("user: EnableOTP: sender and captcha verifier are required")
	case len(o.HMACKey) < minOTPHMACKeyBytes:
		panic(fmt.Sprintf("user: EnableOTP: HMAC key must be at least %d bytes", minOTPHMACKeyBytes))
	case o.SMSDailyBudget <= 0:
		panic("user: EnableOTP: SMS daily budget must be > 0")
	}
	s.otp = &o
}

// phonePattern 是服务端接受的 E.164：客户端的国家码选择器负责拼成这个形式，服务端不猜测本地号码属于哪个国家。
var phonePattern = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)

// challenge 校验发送方式和接收方，组装 challenge。目前只有短信，接收方是 E.164 手机号。
func challenge(userID, channel, target string, purpose OTPPurpose) (CodeChallenge, error) {
	if channel != OTPChannelSMS {
		return CodeChallenge{}, ErrOTPChannelInvalid
	}
	if !phonePattern.MatchString(target) {
		return CodeChallenge{}, ErrPhoneInvalid
	}
	return CodeChallenge{UserID: userID, Channel: channel, Target: target, Purpose: purpose}, nil
}

// providerOf 是发送方式对应的登录方式。
func providerOf(channel string) string {
	return map[string]string{OTPChannelSMS: ProviderPhone}[channel]
}

// SendLoginCode 发送登录验证码。不论号码是否已经注册都走同一流程，不暴露号码是否存在。
func (s *Service) SendLoginCode(ctx context.Context, channel, target, captchaToken, ip string) (*CodeSent, error) {
	c, err := challenge("", channel, target, OTPPurposeLogin)
	if err != nil {
		return nil, fmt.Errorf("send login code: %w", err)
	}
	return s.sendCode(ctx, c, captchaToken, ip)
}

// SendBindCode 发送绑定验证码（†：spec 声明 recent_auth，前台 server 在调用前检查）。不检查号码是否被占用：未证明持有号码之前不暴露它属于哪个账号。
func (s *Service) SendBindCode(ctx context.Context, userID, channel, target, captchaToken, ip string) (*CodeSent, error) {
	c, err := challenge(userID, channel, target, OTPPurposeBind)
	if err != nil {
		return nil, fmt.Errorf("send bind code: %w", err)
	}
	return s.sendCode(ctx, c, captchaToken, ip)
}

// SendReauthCode 向当前账号已绑定的手机号发送重新验证的验证码。号码由账号得出，不接受客户端指定：拿到别人会话的人
// 不能把码发到自己的号码上。
func (s *Service) SendReauthCode(ctx context.Context, userID, captchaToken, ip string) (*CodeSent, error) {
	c, err := s.reauthChallenge(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("send reauth code: %w", err)
	}
	return s.sendCode(ctx, c, captchaToken, ip)
}

func (s *Service) reauthChallenge(ctx context.Context, userID string) (CodeChallenge, error) {
	if s.otp == nil {
		return CodeChallenge{}, ErrOTPUnavailable
	}
	idn, err := s.identities.GetByUserAndProvider(ctx, userID, ProviderPhone)
	if err != nil {
		return CodeChallenge{}, err
	}
	return CodeChallenge{UserID: userID, Channel: OTPChannelSMS, Target: idn.Subject, Purpose: OTPPurposeReauth}, nil
}

// sendCode 是三种用途共用的发码：冷却预检 → 人机验证 → 事务里（加锁、复核冷却、扣配额、换新码）→ 事务外发送。
// 预检让冷却中的请求不消耗人机验证凭证和配额；正确性由事务里的锁和复核保证。
func (s *Service) sendCode(ctx context.Context, c CodeChallenge, captchaToken, ip string) (*CodeSent, error) {
	if s.otp == nil {
		return nil, ErrOTPUnavailable
	}
	wait, err := s.codes.ResendAfter(ctx, c, otpResendInterval)
	if err != nil {
		return nil, fmt.Errorf("send code: %w", err)
	}
	if wait > 0 {
		return nil, ErrOTPSendLimited.WithRetryAfter(wait)
	}
	valid, err := s.otp.Captcha.Verify(ctx, captchaToken, ip)
	if err != nil {
		s.log().WarnContext(ctx, "user: captcha verifier unavailable", slog.Any("error", err))
		return nil, ErrCaptchaUnavailable
	}
	if !valid {
		return nil, ErrCaptchaInvalid
	}

	code := secrand.Digits(otpCodeDigits)
	row := &VerificationCode{ID: uuid.NewV7().String(), Challenge: c, CodeHMAC: s.codeHMAC(c, code)}
	err = s.uow.Run(ctx, func(ctx context.Context) error {
		if err := s.codes.Lock(ctx, c); err != nil {
			return err
		}
		// 等锁期间可能已经有并发请求发了码。
		wait, err := s.codes.ResendAfter(ctx, c, otpResendInterval)
		if err != nil {
			return err
		}
		if wait > 0 {
			return ErrOTPSendLimited.WithRetryAfter(wait)
		}
		if err := s.takeSendQuota(ctx, c, ip); err != nil {
			return err
		}
		return s.codes.Replace(ctx, row, otpCodeTTL)
	})
	if err != nil {
		return nil, fmt.Errorf("send code: %w", err)
	}
	// 发送失败不回滚码和配额：超时不能证明供应商没有发出短信，退回配额等于让失败响应绕过预算。
	if err := s.otp.Sender.SendCode(ctx, CodeMessage{Channel: c.Channel, Target: c.Target, Purpose: c.Purpose, Code: code, TTL: otpCodeTTL}); err != nil {
		s.log().ErrorContext(ctx, "user: send verification code failed",
			slog.String("channel", c.Channel), slog.String("purpose", string(c.Purpose)), slog.String("target", maskTarget(c.Target)), slog.Any("error", err))
		return nil, ErrOTPSendFailed
	}
	return &CodeSent{ExpiresIn: otpCodeTTL, ResendAfter: otpResendInterval}, nil
}

// takeSendQuota 依次扣号码、IP 和全站预算的配额，任一项用完就返回错误，由调用方回滚整个事务（已扣的一起撤销）。
// 号码只以摘要进入计数项。
func (s *Service) takeSendQuota(ctx context.Context, c CodeChallenge, ip string) error {
	now := time.Now().UTC()
	quotas := []struct {
		key    string
		window time.Duration
		limit  int64
		budget bool
	}{
		{"otp:target:" + c.Channel + ":" + secrand.Hash(c.Target), otpTargetWindow, otpTargetLimit, false},
		{"otp:ip:" + ip, otpIPWindow, otpIPLimit, false},
		{"otp:budget:" + c.Channel, otpBudgetWindow, s.otp.SMSDailyBudget, true},
	}
	for _, q := range quotas {
		start := now.Truncate(q.window)
		ok, err := s.counters.Allow(ctx, q.key, start, q.window, q.limit)
		if err != nil {
			return err
		}
		if ok {
			continue
		}
		if q.budget {
			// 全站预算用完可能是攻击，也可能是预算配小了，按错误级别记录以便报警。
			s.log().ErrorContext(ctx, "user: SMS daily budget exhausted, refusing to send verification codes",
				slog.String("channel", c.Channel), slog.Int64("budget", q.limit))
			return ErrOTPUnavailable
		}
		return ErrOTPSendLimited.WithRetryAfter(start.Add(q.window).Sub(now))
	}
	return nil
}

// consumeCode 对 challenge 的最新一行提交一次。它独立提交，不放进后续账号操作的事务：正确的码在账号停用、绑定冲突
// 或进程崩溃之后也不能再用，答错的次数也不会因为后续回滚而撤销。
func (s *Service) consumeCode(ctx context.Context, c CodeChallenge, code string) (bool, error) {
	ok, err := s.codes.ConsumeLatest(ctx, c, s.codeHMAC(c, code), otpMaxAttempts)
	if err != nil {
		return false, fmt.Errorf("consume code: %w", err)
	}
	return ok, nil
}

// LoginWithCode 是验证码登录：码通过后按 (phone, 号码) 走 Login，第一次登录时建号。码不对一律是登录失败。声明的注册来源
// 在消费验证码之前检查，格式不对时码还能用。
func (s *Service) LoginWithCode(ctx context.Context, lc LoginClient, channel, target, code string) (*IssuedSession, error) {
	if s.otp == nil {
		return nil, ErrOTPUnavailable
	}
	if err := CheckSignupSource(lc.SignupSource); err != nil {
		return nil, fmt.Errorf("login with code: %w", err)
	}
	c, err := challenge("", channel, target, OTPPurposeLogin)
	if err != nil {
		return nil, fmt.Errorf("login with code: %w", err)
	}
	ok, err := s.consumeCode(ctx, c, code)
	if err != nil {
		return nil, fmt.Errorf("login with code: %w", err)
	}
	if !ok {
		return nil, fmt.Errorf("login with code: %w", ErrLoginFailed)
	}
	return s.Login(ctx, lc, ExternalIdentity{Provider: providerOf(channel), Subject: target, AMR: AMROTPSMS})
}

// BindWithCode 用绑定验证码把号码绑定到当前会话的账号（换绑规则见 ResolveBind）。码只能由签发时的账号消费。
func (s *Service) BindWithCode(ctx context.Context, sid, userID, channel, target, code string) (*Identity, error) {
	if s.otp == nil {
		return nil, ErrOTPUnavailable
	}
	c, err := challenge(userID, channel, target, OTPPurposeBind)
	if err != nil {
		return nil, fmt.Errorf("bind with code: %w", err)
	}
	ok, err := s.consumeCode(ctx, c, code)
	if err != nil {
		return nil, fmt.Errorf("bind with code: %w", err)
	}
	if !ok {
		return nil, fmt.Errorf("bind with code: %w", ErrOTPInvalid)
	}
	return s.BindIdentity(ctx, sid, ExternalIdentity{Provider: providerOf(channel), Subject: target, AMR: AMROTPSMS})
}

// ReauthenticateWithCode 用发到账号已绑定号码的验证码重新验证。号码在签发和提交时各从账号得出一次，Reauthenticate
// 还会再核对一次归属。
func (s *Service) ReauthenticateWithCode(ctx context.Context, sid, userID, code string) error {
	c, err := s.reauthChallenge(ctx, userID)
	if err != nil {
		return fmt.Errorf("reauthenticate with code: %w", err)
	}
	ok, err := s.consumeCode(ctx, c, code)
	if err != nil {
		return fmt.Errorf("reauthenticate with code: %w", err)
	}
	if !ok {
		return fmt.Errorf("reauthenticate with code: %w", ErrOTPInvalid)
	}
	return s.Reauthenticate(ctx, sid, ExternalIdentity{Provider: ProviderPhone, Subject: c.Target, AMR: AMROTPSMS})
}

// checkReauthStrength 是重新验证的强度规则：第三方重新验证的强度弱（授权过的应用会被自动同意），只作为没有更强凭据的
// 账号的兜底。账号有手机号时只接受短信验证码。
func (s *Service) checkReauthStrength(ctx context.Context, userID string, ext ExternalIdentity) error {
	if ext.method() == AMROTPSMS {
		return nil
	}
	_, err := s.identities.GetByUserAndProvider(ctx, userID, ProviderPhone)
	if errors.Is(err, ErrIdentityNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return ErrReauthMethodUnavailable
}

// codeHMAC 把码和 challenge 绑在一起：同一个码换了号码、用途或账号就对不上。
func (s *Service) codeHMAC(c CodeChallenge, code string) string {
	m := hmac.New(sha256.New, s.otp.HMACKey)
	m.Write([]byte(c.Channel + "|" + c.Target + "|" + string(c.Purpose) + "|" + c.UserID + "|" + code))
	return hex.EncodeToString(m.Sum(nil))
}

// PurgeResult 是 user_cleanup 一次删除的各类过期行数。
type PurgeResult struct {
	OAuthStates          int64
	Sessions             int64
	VerificationCodes    int64
	VerificationCounters int64
}

// maskTarget 是脱敏后的号码：只留头尾，用于日志和给本人看的登录方式显示名（Identity.Display）。
func maskTarget(target string) string {
	if len(target) <= 8 {
		return "****"
	}
	return target[:len(target)-8] + "****" + target[len(target)-4:]
}
