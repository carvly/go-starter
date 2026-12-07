package user

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/user/domain"
	"app.local/internal/platform/crypto"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/oauth"
)

func TestWeChatRegistry_OnlyEnabledEntries(t *testing.T) {
	cred := WeChatAppCredentials{AppID: "appid", Secret: "secret"}
	r := wechatRegistry(WeChatConfig{MP: cred, Mini: cred}, oauth.WeChatOptions{})

	var names []string
	for name := range r {
		names = append(names, name)
	}
	slices.Sort(names)
	if want := []string{"wechat-miniprogram", "wechat-mp"}; !slices.Equal(names, want) {
		t.Fatalf("registry entries = %v, want %v", names, want)
	}
	if _, ok := r.Browser("wechat-web"); ok {
		t.Fatal("Browser(wechat-web) ok = true, want false（未配置的入口不能登记）")
	}
	if _, ok := r.NativeEntry("wechat-app"); ok {
		t.Fatal("NativeEntry(wechat-app) ok = true, want false（未配置的入口不能登记）")
	}
}

type cleanerFunc func()

func (f cleanerFunc) DeleteUserData(context.Context, string) error {
	f()
	return nil
}

func TestModule_AddDataCleaner(t *testing.T) {
	m := &Module{}
	called := false
	m.AddDataCleaner(cleanerFunc(func() { called = true }))
	if len(m.dataCleaners) != 1 {
		t.Fatalf("cleaners = %d, want 1", len(m.dataCleaners))
	}
	if err := m.dataCleaners[0].DeleteUserData(t.Context(), "u1"); err != nil || !called {
		t.Fatalf("DeleteUserData called = %v, err = %v", called, err)
	}
}

// USER_AUTH_MODE 决定前台鉴权：session 只认 bearer token；gateway 只认网关转来的签名断言。
func TestModule_MiddlewareFollowsAuthMode(t *testing.T) {
	priv, pub, err := crypto.NewAssertionKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := crypto.NewAssertionSigner(priv, "k1")
	verifier, _ := crypto.NewAssertionVerifier(map[string]string{"k1": pub})
	assertion, _ := signer.Sign(crypto.Assertion{UserID: "u-1", SessionID: "s-1"})

	call := func(mw echo.MiddlewareFunc, assertion string) int {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if assertion != "" {
			req.Header.Set(httpserver.HeaderAuthAssertion, assertion)
		}
		rec := httptest.NewRecorder()
		err := mw(func(c *echo.Context) error { return c.NoContent(http.StatusNoContent) })(echo.New().NewContext(req, rec))
		if err != nil {
			return httpserver.StatusOf(err)
		}
		return rec.Code
	}
	gateway := New(Deps{Config: Config{JWTKeyID: "kid", JWTSigningKey: "secret", AuthMode: AuthModeGateway}, AssertionVerifier: verifier})
	if got := call(gateway.Middleware(), assertion); got != http.StatusNoContent {
		t.Errorf("gateway 模式带断言 = %d, want 204", got)
	}
	if got := call(gateway.Middleware(), ""); got != http.StatusUnauthorized {
		t.Errorf("gateway 模式不带断言 = %d, want 401", got)
	}
	session := New(Deps{Config: Config{JWTKeyID: "kid", JWTSigningKey: "secret", AuthMode: AuthModeSession}, AssertionVerifier: verifier})
	if got := call(session.Middleware(), assertion); got != http.StatusUnauthorized {
		t.Errorf("session 模式只认 bearer token，带断言 = %d, want 401", got)
	}
}

// 每个原生入口都要登记会话属于哪个客户端，否则登录时一律当作未知入口。
func TestNativeClients_CoverEveryNativeEntry(t *testing.T) {
	cred := WeChatAppCredentials{AppID: "appid", Secret: "secret"}
	r := wechatRegistry(WeChatConfig{Web: cred, MP: cred, Mini: cred, App: cred}, oauth.WeChatOptions{})
	for name, entry := range r {
		if entry.Native == nil {
			continue
		}
		if _, ok := nativeClients[name]; !ok {
			t.Errorf("原生入口 %s 没有登记在 nativeClients 里", name)
		}
	}
	for name := range nativeClients {
		if _, ok := r.NativeEntry(name); !ok {
			t.Errorf("nativeClients 登记了不存在的原生入口 %s", name)
		}
	}
}

// 配置启用了内置策略时，再登记自定义策略必须在启动时失败，不能悄悄覆盖。
func TestSetSessionPolicy_ConflictsWithConfiguredPolicy(t *testing.T) {
	m := New(Deps{Config: Config{JWTSigningKey: "k", JWTKeyID: "kid", SessionSlotLimit: 1}})
	defer func() {
		if recover() == nil {
			t.Error("配置启用内置策略后 SetSessionPolicy 应 panic")
		}
	}()
	m.SetSessionPolicy(domain.NewSlotLimit(2))
}

type nopCaptcha struct{}

func (nopCaptcha) Verify(context.Context, string, string) (bool, error) { return true, nil }

func otpModule(t *testing.T, enabled bool) *Module {
	t.Helper()
	cfg := Config{JWTSigningKey: "k", JWTKeyID: "kid"}
	if enabled {
		cfg.OTPHMACKey, cfg.SMSDailyBudget = strings.Repeat("k", 32), 10
		cfg.AliyunSMS = AliyunSMSConfig{AccessKeyID: "ak", AccessKeySecret: "s", SignName: "签名", TemplateCode: "SMS_1"}
	}
	return New(Deps{Config: cfg})
}

func mustPanic(t *testing.T, want string, f func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("应该 panic（%s）", want)
		}
		if msg, _ := r.(string); !strings.Contains(msg, want) {
			t.Fatalf("panic = %v, want 包含 %q", r, want)
		}
	}()
	f()
}

// 验证码的装配错误在启动时暴露：配置启用了就必须登记人机验证，不能出现接口看似可用、调用时才失败。
func TestSetCaptchaVerifier_StartupChecks(t *testing.T) {
	mustPanic(t, "disabled", func() { otpModule(t, false).SetCaptchaVerifier(nopCaptcha{}) })
	mustPanic(t, "required", func() { otpModule(t, true).SetCaptchaVerifier(nil) })
	mustPanic(t, "already", func() {
		m := otpModule(t, true)
		m.SetCaptchaVerifier(nopCaptcha{})
		m.SetCaptchaVerifier(nopCaptcha{})
	})
	mustPanic(t, "SetCaptchaVerifier was not called", func() { otpModule(t, true).checkOTP() })

	otpModule(t, false).checkOTP()
	m := otpModule(t, true)
	if _, ok := m.smsSender.(aliyunSender); !ok {
		t.Fatalf("配置了阿里云短信，发送方 = %T", m.smsSender)
	}
	m.SetCaptchaVerifier(nopCaptcha{})
	m.checkOTP()
}
