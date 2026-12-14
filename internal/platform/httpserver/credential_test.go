package httpserver_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"app.local/internal/config"
	"app.local/internal/kit/authn"
	"app.local/internal/platform/crypto"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/tracing"
)

const (
	testPublicBaseURL = "https://api.example.com"
	testWebOrigin     = "https://app.example.com"
)

// credentialIdentifier 像真实的会话识别器一样经 RequestCredential 取凭据：令牌 valid 是 u-1，replaced 是被顶掉，broken 是
// 查询失败，其余失效。
func credentialIdentifier(c *echo.Context) (httpserver.UserSession, bool, error) {
	cred, err := httpserver.RequestCredential(c)
	if err != nil {
		return httpserver.UserSession{}, false, err
	}
	token := cred.Value
	if cred.Source == httpserver.CredentialHeader {
		token = strings.TrimPrefix(token, "Bearer ")
	}
	switch token {
	case "valid":
		return httpserver.UserSession{UserID: "u-1", SessionID: "s-1"}, true, nil
	case "replaced":
		return httpserver.UserSession{}, false, authn.ErrSessionReplaced
	case "broken":
		return httpserver.UserSession{}, false, errIdentifyFailed
	default:
		return httpserver.UserSession{}, false, authn.ErrInvalidToken
	}
}

func writeRoutes(g *echo.Group) {
	identityRoutes(g)
	// 读身份的写操作。
	g.POST("/write", func(c *echo.Context) error {
		s, err := httpserver.UserSessionFrom(c)
		if err != nil {
			return err
		}
		return c.String(http.StatusOK, s.UserID)
	})
	// 不读身份的写操作（支付回调、表单回调）。
	g.POST("/callback", func(c *echo.Context) error { return c.String(http.StatusOK, "ok") })
}

func newCookieServer(t *testing.T, id httpserver.UserIdentifier) *echo.Echo {
	t.Helper()
	e, err := httpserver.New(declared(httpserver.Deps{
		Tracer: tracing.Disabled(),
		Logger: discardLogger(),
		HTTP: config.HTTPConfig{BodyLimitBytes: 1 << 20, RequestTimeout: 5 * time.Second, GlobalRateLimitPerSecond: 1000,
			PublicBaseURL: testPublicBaseURL, SessionCookieOrigins: []string{testWebOrigin}},
		CORS:            config.CORSConfig{AllowOrigins: []string{testWebOrigin}},
		Routes:          []func(*echo.Group){writeRoutes},
		UserIdentifiers: []httpserver.UserIdentifier{id},
	}))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func send(e *echo.Echo, method, path string, header map[string]string, cookies ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.Header.Add(echo.HeaderCookie, c)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func sessionCookie(token string) string { return httpserver.SessionCookieName + "=" + token }

// clearedSessionCookie 报告响应是否下发了清除会话 cookie 的 Set-Cookie。
func clearedSessionCookie(rec *httptest.ResponseRecorder) bool {
	for _, c := range rec.Result().Cookies() {
		if c.Name == httpserver.SessionCookieName && c.MaxAge < 0 && c.Value == "" && c.Path == "/" {
			return true
		}
	}
	return false
}

// 有前台识别器时必须配 HTTP_PUBLIC_BASE_URL：不认 cookie 的前台 server 会把只带 cookie 的已登录请求当成匿名。来源名单可以为空
// （没有 Web 端的项目）。
func TestSessionCookie_RequiredWithIdentifier(t *testing.T) {
	deps := func(h config.HTTPConfig) httpserver.Deps {
		h.BodyLimitBytes, h.RequestTimeout, h.GlobalRateLimitPerSecond = 1<<20, 5*time.Second, 1000
		return declared(httpserver.Deps{
			Tracer: tracing.Disabled(), Logger: discardLogger(), HTTP: h,
			CORS:            config.CORSConfig{AllowOrigins: []string{testWebOrigin}},
			UserIdentifiers: []httpserver.UserIdentifier{credentialIdentifier},
		})
	}
	if _, err := httpserver.New(deps(config.HTTPConfig{})); err == nil || !strings.Contains(err.Error(), "HTTP_PUBLIC_BASE_URL") {
		t.Errorf("有识别器、没有 HTTP_PUBLIC_BASE_URL 时 New error = %v，want 拒绝启动", err)
	}
	if _, err := httpserver.New(deps(config.HTTPConfig{PublicBaseURL: testPublicBaseURL})); err != nil {
		t.Errorf("来源名单为空时 New error = %v，want 可以启动", err)
	}
}

func TestSessionCookieFrom(t *testing.T) {
	if got := httpserver.SessionCookieFrom(config.HTTPConfig{}); got.Name != "" {
		t.Errorf("没配公开地址 = %+v，want 零值", got)
	}
	if got := httpserver.SessionCookieFrom(config.HTTPConfig{PublicBaseURL: testPublicBaseURL}); got.Name != "__Host-session" || !got.Secure {
		t.Errorf("https = %+v", got)
	}
	if got := httpserver.SessionCookieFrom(config.HTTPConfig{PublicBaseURL: "http://localhost:8080"}); got.Name != "__Host-session" || !got.Secure {
		t.Errorf("本机地址 = %+v", got)
	}
	if got := httpserver.SessionCookieFrom(config.HTTPConfig{PublicBaseURL: "http://api.test.example.com"}); got.Name != "session" || got.Secure {
		t.Errorf("明文 origin = %+v", got)
	}
	c := httpserver.SessionCookieFrom(config.HTTPConfig{PublicBaseURL: testPublicBaseURL}).Cookie("t", time.Now().Add(time.Hour))
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" || c.MaxAge <= 0 {
		t.Errorf("会话 cookie = %+v", c)
	}
}

// 带了令牌就不会被当成匿名，cookie 和 Authorization 一样；两者都有以 Authorization 为准。
func TestCredential_CookieIsACredential(t *testing.T) {
	e := newCookieServer(t, credentialIdentifier)
	for _, tc := range []struct {
		name    string
		header  map[string]string
		cookies []string
		status  int
		body    string
	}{
		{"有效 cookie", nil, []string{sessionCookie("valid")}, http.StatusOK, "u-1"},
		{"空值 cookie 等同没有", nil, []string{sessionCookie("")}, http.StatusOK, "anonymous"},
		{"https 部署不认不带前缀的名字", nil, []string{"session=valid"}, http.StatusOK, "anonymous"},
		{"无效 cookie", nil, []string{sessionCookie("expired")}, http.StatusUnauthorized, "invalid_token"},
		{"同名 cookie 重复", nil, []string{sessionCookie("valid") + "; " + sessionCookie("other")}, http.StatusUnauthorized, "invalid_token"},
		{"同名 cookie 分在两个头里", nil, []string{sessionCookie("valid"), sessionCookie("other")}, http.StatusUnauthorized, "invalid_token"},
		{"Bearer 有效、cookie 无效", map[string]string{echo.HeaderAuthorization: "Bearer valid"}, []string{sessionCookie("expired")}, http.StatusOK, "u-1"},
		{"Bearer 无效、cookie 有效", map[string]string{echo.HeaderAuthorization: "Bearer expired"}, []string{sessionCookie("valid")}, http.StatusUnauthorized, "invalid_token"},
	} {
		rec := send(e, http.MethodGet, "/v1/feed", tc.header, tc.cookies...)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.body) {
			t.Errorf("%s = %d %s, want %d %s", tc.name, rec.Code, rec.Body.String(), tc.status, tc.body)
		}
	}
}

// cookie 凭据失效时服务端清掉它（JS 删不掉 httpOnly cookie）：经门槛中间件读身份和 handler 读身份都清；Authorization 凭据
// 失效、查询失败（500）时不清。
func TestCredential_InvalidCookieCleared(t *testing.T) {
	e := newCookieServer(t, credentialIdentifier)
	for _, path := range []string{"/v1/feed", "/v1/me", "/v1/me-unguarded"} {
		for token, code := range map[string]string{"expired": "invalid_token", "replaced": "session_replaced"} {
			rec := send(e, http.MethodGet, path, nil, sessionCookie(token))
			wantCode(t, path+" "+token, rec, http.StatusUnauthorized, code)
			if !clearedSessionCookie(rec) {
				t.Errorf("%s %s：cookie 失效时应清除，Set-Cookie = %q", path, token, rec.Header().Values("Set-Cookie"))
			}
		}
	}
	dup := send(e, http.MethodGet, "/v1/feed", nil, sessionCookie("a"), sessionCookie("b"))
	if !clearedSessionCookie(dup) {
		t.Errorf("同名 cookie 重复时应清除，Set-Cookie = %q", dup.Header().Values("Set-Cookie"))
	}
	if rec := send(e, http.MethodGet, "/v1/feed", map[string]string{echo.HeaderAuthorization: "Bearer expired"}); len(rec.Result().Cookies()) != 0 {
		t.Errorf("Bearer 凭据失效不应下发 Set-Cookie：%q", rec.Header().Values("Set-Cookie"))
	}
	if rec := send(e, http.MethodGet, "/v1/feed", nil, sessionCookie("broken")); rec.Code != http.StatusInternalServerError || clearedSessionCookie(rec) {
		t.Errorf("查询失败 = %d，Set-Cookie = %q，want 500 且不清 cookie", rec.Code, rec.Header().Values("Set-Cookie"))
	}
	if rec := send(e, http.MethodGet, "/v1/content", nil, sessionCookie("expired")); rec.Code != http.StatusOK || clearedSessionCookie(rec) {
		t.Errorf("不读身份的请求 = %d，Set-Cookie = %q，want 照常处理、不清", rec.Code, rec.Header().Values("Set-Cookie"))
	}
}

func TestCredential_VaryCookie(t *testing.T) {
	e := newCookieServer(t, credentialIdentifier)
	rec := send(e, http.MethodGet, "/v1/feed", nil, sessionCookie("valid"))
	vary := strings.Join(rec.Header().Values(echo.HeaderVary), ",")
	if !strings.Contains(vary, echo.HeaderAuthorization) || !strings.Contains(vary, echo.HeaderCookie) {
		t.Errorf("读了身份的响应 Vary = %q，want 含 Authorization 和 Cookie", vary)
	}
}

// cookie 凭据的写请求要求 Origin 在名单里、Sec-Fetch-Site 是同源或同站；Bearer 凭据不检查，不读身份的写操作不受影响。
func TestCredential_CookieWritesRequireTrustedOrigin(t *testing.T) {
	e := newCookieServer(t, credentialIdentifier)
	csrfCases(t, e, sessionCookie("valid"))
}

// 网关模式下（拆出去、只有 platform 的服务）同样检查：断言有效也要 403。
func TestCredential_CookieWritesRequireTrustedOrigin_Gateway(t *testing.T) {
	s, pub := assertionPair(t, "k1")
	v, _ := crypto.NewAssertionVerifier(map[string]string{"k1": pub})
	token, _ := s.Sign(crypto.Assertion{UserID: "u-1", SessionID: "s-1"})
	gateway := httpserver.NewGatewayIdentifier(v)
	// 网关为只带 cookie 的请求换到了断言，原样转给后端（不合成 Authorization）。
	withAssertion := func(c *echo.Context) (httpserver.UserSession, bool, error) {
		c.Request().Header.Set(httpserver.HeaderAuthAssertion, token)
		return gateway(c)
	}
	csrfCases(t, newCookieServer(t, withAssertion), sessionCookie("valid"))
}

func csrfCases(t *testing.T, e *echo.Echo, cookie string) {
	t.Helper()
	for _, tc := range []struct {
		name   string
		path   string
		header map[string]string
		cookie bool
		status int
	}{
		{"可信来源", "/v1/write", map[string]string{echo.HeaderOrigin: testWebOrigin}, true, http.StatusOK},
		{"可信来源、同站", "/v1/write", map[string]string{echo.HeaderOrigin: testWebOrigin, "Sec-Fetch-Site": "same-site"}, true, http.StatusOK},
		{"来源不在名单", "/v1/write", map[string]string{echo.HeaderOrigin: "https://evil.example.com"}, true, http.StatusForbidden},
		{"缺 Origin", "/v1/write", nil, true, http.StatusForbidden},
		{"跨站", "/v1/write", map[string]string{echo.HeaderOrigin: testWebOrigin, "Sec-Fetch-Site": "cross-site"}, true, http.StatusForbidden},
		{"Bearer 凭据不检查", "/v1/write", map[string]string{echo.HeaderOrigin: "https://evil.example.com", echo.HeaderAuthorization: "Bearer valid"}, false, http.StatusOK},
		{"不读身份的写操作", "/v1/callback", map[string]string{echo.HeaderOrigin: "https://evil.example.com"}, true, http.StatusOK},
	} {
		var cookies []string
		if tc.cookie {
			cookies = []string{cookie}
		}
		rec := send(e, http.MethodPost, tc.path, tc.header, cookies...)
		if rec.Code != tc.status {
			t.Errorf("%s = %d %s, want %d", tc.name, rec.Code, rec.Body.String(), tc.status)
		}
		if tc.status == http.StatusForbidden && !strings.Contains(rec.Body.String(), `"code":"cross_site_request"`) {
			t.Errorf("%s：错误码 = %s, want cross_site_request", tc.name, rec.Body.String())
		}
	}
}
