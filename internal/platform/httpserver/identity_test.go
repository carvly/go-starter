package httpserver_test

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/prometheus/client_golang/prometheus"

	"app.local/internal/config"
	"app.local/internal/kit/authn"
	"app.local/internal/kit/logctx"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/tracing"
)

// fakeIdentifier 按 Authorization 给出识别结果，并记下被调用的次数。
type fakeIdentifier struct{ calls atomic.Int32 }

var errIdentifyFailed = errors.New("session store down")

func (f *fakeIdentifier) identify(c *echo.Context) (httpserver.UserSession, bool, error) {
	f.calls.Add(1)
	switch c.Request().Header.Get(echo.HeaderAuthorization) {
	case "":
		return httpserver.UserSession{}, false, nil
	case "Bearer valid":
		return httpserver.UserSession{UserID: "u-1", SessionID: "s-1"}, true, nil
	case "Bearer broken":
		return httpserver.UserSession{}, false, errIdentifyFailed
	default:
		return httpserver.UserSession{}, false, authn.ErrInvalidToken
	}
}

func identityRoutes(g *echo.Group) {
	// 不读身份。
	g.GET("/content", func(c *echo.Context) error { return c.String(http.StatusOK, "generic") })
	// 登录可选。
	g.GET("/feed", func(c *echo.Context) error {
		s, ok, err := httpserver.OptionalUserSessionFrom(c)
		if err != nil {
			return err
		}
		if !ok {
			return c.String(http.StatusOK, "anonymous")
		}
		return c.String(http.StatusOK, s.UserID)
	})
	// 必须登录，但故意没挂 NewRequireUser：handler 里的 UserSessionFrom 仍然拒绝。
	g.GET("/me-unguarded", func(c *echo.Context) error {
		s, err := httpserver.UserSessionFrom(c)
		if err != nil {
			return err
		}
		return c.String(http.StatusOK, s.UserID)
	})
	// 必须登录，挂了 NewRequireUser，handler 里再读两次身份。
	g.GET("/me", func(c *echo.Context) error {
		s, err := httpserver.UserSessionFrom(c)
		if err != nil {
			return err
		}
		if _, _, err := httpserver.OptionalUserSessionFrom(c); err != nil {
			return err
		}
		if len(logctx.Attrs(c.Request().Context())) == 0 {
			return errors.New("user_id should be in the request context")
		}
		return c.String(http.StatusOK, s.UserID)
	}, httpserver.NewRequireUser())
	g.GET("/feed-public", func(c *echo.Context) error {
		c.Response().Header().Set(echo.HeaderCacheControl, "public, max-age=60")
		if _, _, err := httpserver.OptionalUserSessionFrom(c); err != nil {
			return err
		}
		return c.String(http.StatusOK, "x")
	})
	g.GET("/feed-no-store", func(c *echo.Context) error {
		c.Response().Header().Set(echo.HeaderCacheControl, "no-store")
		if _, _, err := httpserver.OptionalUserSessionFrom(c); err != nil {
			return err
		}
		return c.String(http.StatusOK, "x")
	})
}

func newIdentityServer(t *testing.T, ids ...httpserver.UserIdentifier) *echo.Echo {
	t.Helper()
	e, err := httpserver.New(declared(httpserver.Deps{
		Tracer:          tracing.Disabled(),
		Logger:          discardLogger(),
		HTTP:            config.HTTPConfig{BodyLimitBytes: 1 << 20, RequestTimeout: 5 * time.Second, GlobalRateLimitPerSecond: 1000, PublicBaseURL: testPublicBaseURL, SessionCookieOrigins: []string{testWebOrigin}},
		CORS:            config.CORSConfig{AllowOrigins: []string{"https://example.com"}},
		Routes:          []func(*echo.Group){identityRoutes},
		UserIdentifiers: ids,
	}))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func call(e *echo.Echo, path, authorization string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if authorization != "" {
		req.Header.Set(echo.HeaderAuthorization, authorization)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func wantCode(t *testing.T, name string, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status || (code != "" && !strings.Contains(rec.Body.String(), `"code":"`+code+`"`)) {
		t.Errorf("%s = %d %s, want %d %s", name, rec.Code, rec.Body.String(), status, code)
	}
}

// 不读身份的操作不校验令牌：带了无效、识别会出错的令牌照常成功，识别器一次都没调用。
func TestIdentity_NotReadNotChecked(t *testing.T) {
	f := &fakeIdentifier{}
	e := newIdentityServer(t, f.identify)
	for _, authz := range []string{"Bearer expired", "Bearer broken"} {
		if rec := call(e, "/v1/content", authz); rec.Code != http.StatusOK {
			t.Errorf("%s = %d %s, want 200", authz, rec.Code, rec.Body.String())
		}
	}
	if n := f.calls.Load(); n != 0 {
		t.Errorf("识别器被调用 %d 次，want 0", n)
	}
}

// 同一个请求多次读身份（中间件一次、handler 两次）只识别一次。
func TestIdentity_IdentifiedOncePerRequest(t *testing.T) {
	f := &fakeIdentifier{}
	e := newIdentityServer(t, f.identify)
	if rec := call(e, "/v1/me", "Bearer valid"); rec.Code != http.StatusOK || rec.Body.String() != "u-1" {
		t.Fatalf("= %d %s", rec.Code, rec.Body.String())
	}
	if n := f.calls.Load(); n != 1 {
		t.Errorf("识别器被调用 %d 次，want 1", n)
	}
}

// 登录可选：没带令牌匿名，有效令牌有身份，无效令牌和识别失败原样返回错误，不降级成匿名。
func TestIdentity_Optional(t *testing.T) {
	e := newIdentityServer(t, (&fakeIdentifier{}).identify)
	if rec := call(e, "/v1/feed", ""); rec.Code != http.StatusOK || rec.Body.String() != "anonymous" {
		t.Errorf("没带令牌 = %d %s, want 匿名", rec.Code, rec.Body.String())
	}
	if rec := call(e, "/v1/feed", "Bearer valid"); rec.Code != http.StatusOK || rec.Body.String() != "u-1" {
		t.Errorf("有效令牌 = %d %s, want u-1", rec.Code, rec.Body.String())
	}
	wantCode(t, "无效令牌", call(e, "/v1/feed", "Bearer expired"), http.StatusUnauthorized, "invalid_token")
	wantCode(t, "识别失败", call(e, "/v1/feed", "Bearer broken"), http.StatusInternalServerError, "")
}

// 必须登录：没带令牌是 authentication_required，带了无效令牌是 invalid_token；漏挂 NewRequireUser 时 handler 里的
// UserSessionFrom 同样拒绝。
func TestIdentity_Required(t *testing.T) {
	e := newIdentityServer(t, (&fakeIdentifier{}).identify)
	for _, path := range []string{"/v1/me", "/v1/me-unguarded"} {
		wantCode(t, path+" 没带令牌", call(e, path, ""), http.StatusUnauthorized, "authentication_required")
		wantCode(t, path+" 无效令牌", call(e, path, "Bearer expired"), http.StatusUnauthorized, "invalid_token")
		if rec := call(e, path, "Bearer valid"); rec.Code != http.StatusOK || rec.Body.String() != "u-1" {
			t.Errorf("%s 有效令牌 = %d %s", path, rec.Code, rec.Body.String())
		}
	}
}

// 没有提供前台登录的模块：所有请求都是匿名。
func TestIdentity_NoIdentifierMeansAnonymous(t *testing.T) {
	e := newIdentityServer(t)
	if rec := call(e, "/v1/feed", "Bearer valid"); rec.Code != http.StatusOK || rec.Body.String() != "anonymous" {
		t.Errorf("= %d %s, want 匿名", rec.Code, rec.Body.String())
	}
	wantCode(t, "必须登录", call(e, "/v1/me", "Bearer valid"), http.StatusUnauthorized, "authentication_required")
}

func TestIdentity_RejectsMoreThanOneIdentifier(t *testing.T) {
	f := &fakeIdentifier{}
	_, err := httpserver.New(declared(httpserver.Deps{
		Tracer:          tracing.Disabled(),
		Logger:          discardLogger(),
		HTTP:            config.HTTPConfig{BodyLimitBytes: 1 << 20, RequestTimeout: 5 * time.Second, GlobalRateLimitPerSecond: 1000, PublicBaseURL: testPublicBaseURL, SessionCookieOrigins: []string{testWebOrigin}},
		CORS:            config.CORSConfig{AllowOrigins: []string{"https://example.com"}},
		UserIdentifiers: []httpserver.UserIdentifier{f.identify, f.identify},
	}))
	if err == nil || !strings.Contains(err.Error(), "user identifiers") {
		t.Fatalf("两个识别器时 New 应返回错误，got %v", err)
	}
}

// 读了身份的响应因人而异：不论识别结果，都带 Vary: Authorization 和 Cache-Control: private；handler 设的 public 换成
// private，no-store 保留；不读身份的响应不受影响。
func TestIdentity_ResponsesThatReadIdentityArePrivate(t *testing.T) {
	e := newIdentityServer(t, (&fakeIdentifier{}).identify)
	for _, tc := range []struct{ path, authz string }{
		{"/v1/feed", ""}, {"/v1/feed", "Bearer valid"}, {"/v1/feed", "Bearer expired"}, {"/v1/me", ""},
	} {
		rec := call(e, tc.path, tc.authz)
		if !variesByAuthorization(rec) || rec.Header().Get(echo.HeaderCacheControl) != "private" {
			t.Errorf("%s %q: Vary = %q Cache-Control = %q", tc.path, tc.authz, rec.Header().Values(echo.HeaderVary),
				rec.Header().Get(echo.HeaderCacheControl))
		}
	}
	if cc := call(e, "/v1/feed-public", "Bearer valid").Header().Get(echo.HeaderCacheControl); cc != "max-age=60, private" {
		t.Errorf("public 应换成 private：Cache-Control = %q", cc)
	}
	if cc := call(e, "/v1/feed-no-store", "Bearer valid").Header().Get(echo.HeaderCacheControl); cc != "no-store" {
		t.Errorf("no-store 应保留：Cache-Control = %q", cc)
	}
	rec := call(e, "/v1/content", "Bearer valid")
	if variesByAuthorization(rec) || rec.Header().Get(echo.HeaderCacheControl) != "" {
		t.Errorf("不读身份的响应不应加缓存头：%v", rec.Header())
	}
}

// 识别器只登记在前台 server：后台和内部端口上调用 UserSessionFrom，即使请求带了有效的 Authorization 也是
// authentication_required，不会识别出一个前台用户。
func TestIdentity_OnlyOnFrontServer(t *testing.T) {
	whoami := func(g *echo.Group) {
		g.GET("/user-whoami", func(c *echo.Context) error {
			s, err := httpserver.UserSessionFrom(c)
			if err != nil {
				return err
			}
			return c.String(http.StatusOK, s.UserID)
		})
	}
	admin := newAdminServer(t, httpserver.AdminDeps{Routes: []func(*echo.Group){whoami}})
	rec := do(admin, http.MethodGet, "/admin/v1/user-whoami", map[string]string{echo.HeaderAuthorization: "Bearer valid"})
	wantCode(t, "后台", rec, http.StatusUnauthorized, "authentication_required")

	internal, err := httpserver.NewInternalAPI(httpserver.InternalDeps{
		Logger:  slog.New(slog.DiscardHandler),
		HTTP:    config.HTTPConfig{BodyLimitBytes: 1 << 20, RequestTimeout: 5 * time.Second, GlobalRateLimitPerSecond: 1000},
		Routes:  []func(*echo.Group){whoami},
		Metrics: prometheus.NewRegistry(),
		Tracer:  tracing.Disabled(),
	})
	if err != nil {
		t.Fatal(err)
	}
	wantCode(t, "内部端口", call(internal, httpserver.InternalPrefix+"/user-whoami", "Bearer valid"), http.StatusUnauthorized, "authentication_required")
}

func variesByAuthorization(rec *httptest.ResponseRecorder) bool {
	return strings.Contains(strings.Join(rec.Header().Values(echo.HeaderVary), ","), echo.HeaderAuthorization)
}

// "没带令牌"只有一种：Authorization 不存在或每个值都为空。多个 Authorization 头时按格式不对的令牌处理，不能只看第一个值。
func TestAuthorization_OnlyAbsentOrEmptyIsAnonymous(t *testing.T) {
	for name, tc := range map[string]struct {
		values  []string
		value   string
		present bool
	}{
		"没有":           {nil, "", false},
		"空串":           {[]string{""}, "", false},
		"全是空白":         {[]string{"  "}, "", false},
		"多个都为空":        {[]string{"", ""}, "", false},
		"一个令牌":         {[]string{"Bearer t"}, "Bearer t", true},
		"第一个为空、第二个有令牌": {[]string{"", "Bearer t"}, "", true},
		"两个令牌":         {[]string{"Bearer a", "Bearer b"}, "", true},
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		for _, v := range tc.values {
			req.Header.Add(echo.HeaderAuthorization, v)
		}
		value, present := httpserver.Authorization(req)
		if value != tc.value || present != tc.present {
			t.Errorf("%s: = %q %v, want %q %v", name, value, present, tc.value, tc.present)
		}
	}
}

// 多行 Cache-Control 合并后再改写：后一行的 no-store 不能丢；private="Set-Cookie" 只限制个别字段，仍要追加 private。
func TestIdentity_CacheControlMergesAllLines(t *testing.T) {
	route := func(values ...string) func(*echo.Group) {
		return func(g *echo.Group) {
			g.GET("/x", func(c *echo.Context) error {
				for _, v := range values {
					c.Response().Header().Add(echo.HeaderCacheControl, v)
				}
				if _, _, err := httpserver.OptionalUserSessionFrom(c); err != nil {
					return err
				}
				return c.String(http.StatusOK, "x")
			})
		}
	}
	for want, values := range map[string][]string{
		"max-age=60, no-store":                     {"max-age=60", "no-store"},
		`private="Set-Cookie", max-age=5, private`: {`private="Set-Cookie", max-age=5`},
		"max-age=5, private":                       {"public", "max-age=5"},
	} {
		e, err := httpserver.New(declared(httpserver.Deps{
			Tracer:          tracing.Disabled(),
			Logger:          discardLogger(),
			HTTP:            config.HTTPConfig{BodyLimitBytes: 1 << 20, RequestTimeout: 5 * time.Second, GlobalRateLimitPerSecond: 1000, PublicBaseURL: testPublicBaseURL, SessionCookieOrigins: []string{testWebOrigin}},
			CORS:            config.CORSConfig{AllowOrigins: []string{"https://example.com"}},
			Routes:          []func(*echo.Group){route(values...)},
			UserIdentifiers: []httpserver.UserIdentifier{(&fakeIdentifier{}).identify},
		}))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(call(e, "/v1/x", "").Header().Values(echo.HeaderCacheControl), ","); got != want {
			t.Errorf("%v: Cache-Control = %q, want %q", values, got, want)
		}
	}
}
