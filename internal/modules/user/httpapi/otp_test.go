package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/user/domain"
	"app.local/internal/modules/user/domain/domaintest"
	"app.local/internal/platform/crypto"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/oauth"
)

const otpPhone = "+8613800000001"

type otpServer struct {
	e      *echo.Echo
	svc    *domain.Service
	fakes  *domaintest.Fakes
	issuer *crypto.TokenIssuer
	sender *domaintest.CodeSender
}

func newOTPServer(t *testing.T) *otpServer {
	t.Helper()
	e, svc, fakes, issuer := newFlowServerWith(t, oauth.Registry{})
	sender := &domaintest.CodeSender{}
	svc.EnableOTP(domain.OTP{Sender: sender, Captcha: domaintest.PassingCaptcha(), HMACKey: []byte(domaintest.OTPHMACKey), SMSDailyBudget: 100})
	return &otpServer{e: e, svc: svc, fakes: fakes, issuer: issuer, sender: sender}
}

func (s *otpServer) post(t *testing.T, method, path string, body any, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(string(raw)))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return doRequest(t, s.e, req)
}

func (s *otpServer) sendLoginCode(t *testing.T, phone string) string {
	t.Helper()
	rec := s.post(t, http.MethodPost, "/v1/auth/otp/send", map[string]string{"channel": "sms", "target": phone, "captcha_token": "ok"}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"expires_in":300`) || !strings.Contains(rec.Body.String(), `"resend_after":60`) {
		t.Fatalf("send = %d %s", rec.Code, rec.Body.String())
	}
	return s.sender.Last(t).Code
}

// wechatSession 用微信建一个账号和会话，返回 access token。recent 为 false 时 auth_time 在重新验证窗口之外。
func (s *otpServer) wechatSession(t *testing.T, subject string, recent bool) (*domain.Session, string) {
	t.Helper()
	tokens, err := s.svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeb}, domain.ExternalIdentity{Provider: domain.ProviderWeChat, Subject: subject})
	if err != nil {
		t.Fatal(err)
	}
	sess := tokens.Session
	if !recent {
		if err := s.fakes.Sessions.UpdateAuthTime(t.Context(), sess.ID, time.Now().Add(-time.Hour), domain.ProviderWeChat); err != nil {
			t.Fatal(err)
		}
	}
	access, err := s.issuer.Issue(sess.UserID, sess.ID, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return &sess, access
}

func bearer(access string) map[string]string {
	return map[string]string{echo.HeaderAuthorization: "Bearer " + access}
}

func TestOTPLogin_WebEndToEnd(t *testing.T) {
	s := newOTPServer(t)
	code := s.sendLoginCode(t, otpPhone)
	rec := s.post(t, http.MethodPost, "/v1/auth/otp/login", map[string]string{"channel": "sms", "target": otpPhone, "code": code},
		map[string]string{"Origin": "https://app.example.com", httpserver.HeaderClientPlatform: "web"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"refresh_delivery":"cookie"`) || strings.Contains(rec.Body.String(), "refresh_token") {
		t.Fatalf("login = %d %s, want cookie 交付", rec.Code, rec.Body.String())
	}
	sess := onlySession(t, s.fakes)
	if sess.Client != domain.ClientWeb || len(sess.AMR) != 1 || sess.AMR[0] != domain.AMROTPSMS {
		t.Errorf("session = %+v", sess)
	}
}

// 客户端信息在消费验证码之前检查：不合法时码还没用掉，修正后可以用同一个码重试。
func TestOTPLogin_ChecksClientBeforeConsumingCode(t *testing.T) {
	s := newOTPServer(t)
	code := s.sendLoginCode(t, otpPhone)
	body := map[string]string{"channel": "sms", "target": otpPhone, "code": code}
	for _, platform := range []string{"", "Android", "wechat-minigame"} {
		rec := s.post(t, http.MethodPost, "/v1/auth/otp/login", body, map[string]string{httpserver.HeaderClientPlatform: platform})
		if !hasCode(rec, http.StatusBadRequest, "client_platform_invalid") || !strings.Contains(rec.Body.String(), "验证码登录") {
			t.Errorf("X-Client-Platform=%q: %d %s", platform, rec.Code, rec.Body.String())
		}
	}
	if rec := s.post(t, http.MethodPost, "/v1/auth/otp/login", body, map[string]string{httpserver.HeaderClientPlatform: "ios"}); !hasCode(rec, http.StatusBadRequest, "device_class_invalid") {
		t.Errorf("App 缺 device_class: %d %s", rec.Code, rec.Body.String())
	}
	body["device_class"] = "phone"
	rec := s.post(t, http.MethodPost, "/v1/auth/otp/login", body, map[string]string{httpserver.HeaderClientPlatform: "ios"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"refresh_delivery":"body"`) {
		t.Fatalf("修正后用同一个码 = %d %s", rec.Code, rec.Body.String())
	}
	if sess := onlySession(t, s.fakes); sess.Client != domain.ClientIOS || sess.DeviceClass != domain.DeviceClassPhone {
		t.Errorf("session = %+v", sess)
	}
}

func TestOTPLogin_WrongCodeIsLoginFailed(t *testing.T) {
	s := newOTPServer(t)
	code := s.sendLoginCode(t, otpPhone)
	wrong := "000000"
	if code == wrong {
		wrong = "000001"
	}
	rec := s.post(t, http.MethodPost, "/v1/auth/otp/login", map[string]string{"channel": "sms", "target": otpPhone, "code": wrong},
		map[string]string{httpserver.HeaderClientPlatform: "web"})
	if !hasCode(rec, http.StatusUnauthorized, "login_failed") {
		t.Errorf("错码 = %d %s, want 401 login_failed", rec.Code, rec.Body.String())
	}
}

func TestSendLoginOTP_ValidationAndCooldown(t *testing.T) {
	s := newOTPServer(t)
	for _, body := range []map[string]string{
		{"channel": "sms", "target": "13800000000", "captcha_token": "ok"},
		{"channel": "email", "target": otpPhone, "captcha_token": "ok"},
		{"channel": "sms", "target": otpPhone},
	} {
		if rec := s.post(t, http.MethodPost, "/v1/auth/otp/send", body, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("body %v = %d %s, want 400", body, rec.Code, rec.Body.String())
		}
	}
	s.sendLoginCode(t, otpPhone)
	rec := s.post(t, http.MethodPost, "/v1/auth/otp/send", map[string]string{"channel": "sms", "target": otpPhone, "captcha_token": "ok"}, nil)
	if !hasCode(rec, http.StatusTooManyRequests, "otp_send_limited") || rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), `"retry_after":`) {
		t.Errorf("冷却中 = %d %s, Retry-After=%q", rec.Code, rec.Body.String(), rec.Header().Get("Retry-After"))
	}
	if rec := s.post(t, http.MethodPost, "/v1/auth/otp/send", map[string]string{"channel": "sms", "target": "+8613800000002", "captcha_token": "bad"}, nil); !hasCode(rec, http.StatusBadRequest, "captcha_invalid") {
		t.Errorf("人机验证没通过 = %d %s", rec.Code, rec.Body.String())
	}
}

func TestOTP_DisabledReturnsUnavailable(t *testing.T) {
	e, _, _, _ := newFlowServerWith(t, oauth.Registry{})
	req := httptest.NewRequest(http.MethodPost, "/v1/auth/otp/send", strings.NewReader(`{"channel":"sms","target":"`+otpPhone+`","captcha_token":"ok"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	if rec := doRequest(t, e, req); !hasCode(rec, http.StatusServiceUnavailable, "otp_unavailable") {
		t.Errorf("没启用验证码 = %d %s, want 503 otp_unavailable", rec.Code, rec.Body.String())
	}
}

func TestBindPhone_RequiresRecentAuthThenBinds(t *testing.T) {
	s := newOTPServer(t)
	_, stale := s.wechatSession(t, "wx-stale", false)
	send := map[string]string{"channel": "sms", "target": otpPhone, "captcha_token": "ok"}
	if rec := s.post(t, http.MethodPost, "/v1/me/identities/otp/send", send, bearer(stale)); !hasCode(rec, http.StatusForbidden, "recent_auth_required") {
		t.Fatalf("没有最近验证 = %d %s, want 403 recent_auth_required", rec.Code, rec.Body.String())
	}
	if s.sender.Count() != 0 {
		t.Fatal("没有最近验证时不能发码")
	}

	_, access := s.wechatSession(t, "wx-1", true)
	if rec := s.post(t, http.MethodPost, "/v1/me/identities/otp/send", send, bearer(access)); rec.Code != http.StatusOK {
		t.Fatalf("send bind = %d %s", rec.Code, rec.Body.String())
	}
	code := s.sender.Last(t).Code
	if rec := s.post(t, http.MethodPut, "/v1/me/identities/phone", map[string]string{"target": otpPhone, "code": "12345"}, bearer(access)); rec.Code != http.StatusBadRequest {
		t.Errorf("5 位验证码 = %d, want 400", rec.Code)
	}
	rec := s.post(t, http.MethodPut, "/v1/me/identities/phone", map[string]string{"target": otpPhone, "code": code}, bearer(access))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"provider":"phone"`) {
		t.Fatalf("bind = %d %s", rec.Code, rec.Body.String())
	}
	if rec := s.post(t, http.MethodPut, "/v1/me/identities/phone", map[string]string{"target": otpPhone, "code": code}, bearer(access)); !hasCode(rec, http.StatusBadRequest, "otp_invalid") {
		t.Errorf("用过的码 = %d %s, want 400 otp_invalid", rec.Code, rec.Body.String())
	}
}

func TestReauthenticateOTP_EndToEnd(t *testing.T) {
	s := newOTPServer(t)
	sess, access := s.wechatSession(t, "wx-1", true)
	if rec := s.post(t, http.MethodPost, "/v1/me/reauthenticate/otp/send", map[string]string{"captcha_token": "ok"}, bearer(access)); !hasCode(rec, http.StatusNotFound, "identity_not_found") {
		t.Fatalf("没有手机号 = %d %s, want 404 identity_not_found", rec.Code, rec.Body.String())
	}
	if _, err := s.svc.SendBindCode(t.Context(), sess.UserID, domain.OTPChannelSMS, otpPhone, "ok", "ip"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.svc.BindWithCode(t.Context(), sess.ID, sess.UserID, domain.OTPChannelSMS, otpPhone, s.sender.Last(t).Code); err != nil {
		t.Fatal(err)
	}

	rec := s.post(t, http.MethodPost, "/v1/me/reauthenticate/otp/send", map[string]string{"captcha_token": "ok"}, bearer(access))
	if rec.Code != http.StatusOK || s.sender.Last(t).Target != otpPhone {
		t.Fatalf("send reauth = %d %s", rec.Code, rec.Body.String())
	}
	before, _ := s.fakes.Sessions.Get(t.Context(), sess.ID)
	if rec := s.post(t, http.MethodPost, "/v1/me/reauthenticate/otp", map[string]string{"code": s.sender.Last(t).Code}, bearer(access)); rec.Code != http.StatusNoContent {
		t.Fatalf("reauth = %d %s", rec.Code, rec.Body.String())
	}
	after, _ := s.fakes.Sessions.Get(t.Context(), sess.ID)
	if !after.AuthTime.After(before.AuthTime) || after.AMR[len(after.AMR)-1] != domain.AMROTPSMS {
		t.Errorf("auth_time %v -> %v, amr = %v", before.AuthTime, after.AuthTime, after.AMR)
	}
}

// 客户端冷启动后用 GET /me 取昵称和头像；登录方式列表带给本人看的显示名：手机号脱敏，微信是授权时的昵称。
func TestMeAndIdentityDisplay(t *testing.T) {
	s := newOTPServer(t)
	tokens, err := s.svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeb},
		domain.ExternalIdentity{Provider: domain.ProviderWeChat, Subject: "wx-1", Name: "小明"})
	if err != nil {
		t.Fatal(err)
	}
	sess := tokens.Session
	access, err := s.issuer.Issue(sess.UserID, sess.ID, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.svc.SendBindCode(t.Context(), sess.UserID, domain.OTPChannelSMS, otpPhone, "ok", "ip"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.svc.BindWithCode(t.Context(), sess.ID, sess.UserID, domain.OTPChannelSMS, otpPhone, s.sender.Last(t).Code); err != nil {
		t.Fatal(err)
	}

	rec := s.get(t, "/v1/me", bearer(access))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"display_name":"小明"`) {
		t.Fatalf("GET /me = %d %s", rec.Code, rec.Body.String())
	}
	rec = s.get(t, "/v1/me/identities", bearer(access))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /me/identities = %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"display":"+86138****0001"`) || !strings.Contains(body, `"display":"小明"`) || strings.Contains(body, otpPhone) {
		t.Errorf("登录方式的显示名 = %s，want 手机号脱敏为 +86138****0001、微信显示昵称，不出现完整号码", body)
	}
}

func (s *otpServer) get(t *testing.T, path string, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return doRequest(t, s.e, req)
}
