package httpserver_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"app.local/internal/config"
	"app.local/internal/kit/authn"
	"app.local/internal/platform/apispec"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/tracing"
)

// fakeMembership 按用户 ID 回答是不是会员；err 非空时查询失败。
type fakeMembership struct {
	members map[string]bool
	err     error
}

func (f fakeMembership) IsMember(_ context.Context, userID string) (bool, error) {
	return f.members[userID], f.err
}

const gateSpec = `
security: [{bearerAuth: []}]
tags: [{name: m}]
paths:
  /pro: {get: {tags: [m], security: [{bearerAuth: [member]}]}}
  /bind: {post: {tags: [m], security: [{bearerAuth: [recent_auth]}]}}
  /both: {post: {tags: [m], security: [{bearerAuth: [member, recent_auth]}]}}
  /me: {get: {tags: [m]}}
`

// gateUsers 按 Authorization 给出用户：u-pro 是会员，其他人不是；-fresh 后缀的刚重新验证过。
func gateUsers(c *echo.Context) (httpserver.UserSession, bool, error) {
	h := c.Request().Header.Get(echo.HeaderAuthorization)
	if h == "" {
		return httpserver.UserSession{}, false, nil
	}
	id, ok := strings.CutPrefix(h, "Bearer ")
	if !ok || id == "invalid" {
		return httpserver.UserSession{}, false, authn.ErrInvalidToken
	}
	s := httpserver.UserSession{UserID: strings.TrimSuffix(id, "-fresh"), SessionID: "s"}
	if strings.HasSuffix(id, "-fresh") {
		s.ReauthUntil = time.Now().Add(time.Minute)
	}
	return s, true, nil
}

type gateServer struct {
	e     *echo.Echo
	trail *[]string
}

func newGateServer(t *testing.T, membership httpserver.Membership) gateServer {
	t.Helper()
	ops, err := apispec.ParseAPIOperations([]byte(gateSpec))
	if err != nil {
		t.Fatal(err)
	}
	var trail []string
	mark := func(name string) echo.MiddlewareFunc {
		return func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c *echo.Context) error { trail = append(trail, name); return next(c) }
		}
	}
	handler := func(c *echo.Context) error {
		trail = append(trail, "handler")
		return c.NoContent(http.StatusNoContent)
	}
	var providers []httpserver.Membership
	if membership != nil {
		providers = append(providers, membership)
	}
	e, err := httpserver.New(httpserver.Deps{
		Tracer: tracing.Disabled(),
		Logger: discardLogger(),
		HTTP:   config.HTTPConfig{BodyLimitBytes: 1 << 20, RequestTimeout: 5 * time.Second, GlobalRateLimitPerSecond: 1000, PublicBaseURL: testPublicBaseURL, SessionCookieOrigins: []string{testWebOrigin}},
		CORS:   config.CORSConfig{AllowOrigins: []string{"https://example.com"}},
		Routes: []func(*echo.Group){func(g *echo.Group) {
			// /pro 故意不挂 NewRequireUser：门槛检查不靠模块挂载。
			g.GET("/pro", handler, mark("ratelimit"))
			g.POST("/bind", handler, mark("ratelimit"), httpserver.NewRequireUser())
			g.POST("/both", handler)
			g.GET("/me", handler, httpserver.NewRequireUser())
		}},
		UserIdentifiers: []httpserver.UserIdentifier{gateUsers},
		Operations:      ops,
		Membership:      providers,
	})
	if err != nil {
		t.Fatal(err)
	}
	return gateServer{e: e, trail: &trail}
}

func (s gateServer) do(method, path, authorization string) *httptest.ResponseRecorder {
	*s.trail = nil
	req := httptest.NewRequest(method, path, nil)
	if authorization != "" {
		req.Header.Set(echo.HeaderAuthorization, authorization)
	}
	rec := httptest.NewRecorder()
	s.e.ServeHTTP(rec, req)
	return rec
}

func TestGate_EnforcesDeclaredAccess(t *testing.T) {
	s := newGateServer(t, fakeMembership{members: map[string]bool{"u-pro": true}})
	for _, tc := range []struct {
		name, method, path, auth string
		status                   int
		code                     string
	}{
		{"会员：匿名", http.MethodGet, "/v1/pro", "", 401, "authentication_required"},
		{"会员：令牌无效", http.MethodGet, "/v1/pro", "Bearer invalid", 401, "invalid_token"},
		{"会员：不是会员", http.MethodGet, "/v1/pro", "Bearer u-basic", 403, "membership_required"},
		{"会员：是会员", http.MethodGet, "/v1/pro", "Bearer u-pro", 204, ""},
		{"最近验证：匿名", http.MethodPost, "/v1/bind", "", 401, "authentication_required"},
		{"最近验证：已过期", http.MethodPost, "/v1/bind", "Bearer u-basic", 403, "recent_auth_required"},
		{"最近验证：刚验证过", http.MethodPost, "/v1/bind", "Bearer u-basic-fresh", 204, ""},
		{"两者：都不满足时先说会员", http.MethodPost, "/v1/both", "Bearer u-basic", 403, "membership_required"},
		{"两者：是会员、没验证", http.MethodPost, "/v1/both", "Bearer u-pro", 403, "recent_auth_required"},
		{"两者：都满足", http.MethodPost, "/v1/both", "Bearer u-pro-fresh", 204, ""},
		{"没有门槛", http.MethodGet, "/v1/me", "Bearer u-basic", 204, ""},
		{"没有的路径仍是 404", http.MethodGet, "/v1/nope", "Bearer u-pro", 404, "http_error"},
	} {
		rec := s.do(tc.method, tc.path, tc.auth)
		if rec.Code != tc.status {
			t.Errorf("%s: status = %d %s, want %d", tc.name, rec.Code, rec.Body.String(), tc.status)
			continue
		}
		if tc.code == "" {
			continue
		}
		if body := decodeError(t, rec); body.Code != tc.code {
			t.Errorf("%s: body = %+v, want code %s", tc.name, body, tc.code)
		}
		if strings.Contains(strings.Join(*s.trail, ","), "handler") {
			t.Errorf("%s: 被拒绝时 handler 不能执行，trail = %v", tc.name, *s.trail)
		}
	}
}

// 门槛检查在操作级中间件（限流、mw.Auth）之后、handler 之前：限流照样先计数，现有顺序不变。
func TestGate_RunsAfterOperationMiddlewares(t *testing.T) {
	s := newGateServer(t, fakeMembership{members: map[string]bool{"u-pro": true}})
	s.do(http.MethodGet, "/v1/pro", "")
	if got := strings.Join(*s.trail, ","); got != "ratelimit" {
		t.Errorf("匿名请求 trail = %q, want 限流先执行、handler 不执行", got)
	}
	s.do(http.MethodGet, "/v1/pro", "Bearer u-pro")
	if got := strings.Join(*s.trail, ","); got != "ratelimit,handler" {
		t.Errorf("trail = %q", got)
	}
}

func TestGate_MembershipLookupFailureIsServerError(t *testing.T) {
	s := newGateServer(t, fakeMembership{err: errors.New("db down")})
	if rec := s.do(http.MethodGet, "/v1/pro", "Bearer u-pro"); rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500（查不到会员不放行）", rec.Code)
	}
}

func TestNew_RejectsUndeclaredRoutesAndMissingProvider(t *testing.T) {
	ops, err := apispec.ParseAPIOperations([]byte(gateSpec))
	if err != nil {
		t.Fatal(err)
	}
	handler := func(c *echo.Context) error { return nil }
	build := func(ops []apispec.APIOperation, routes func(*echo.Group), membership ...httpserver.Membership) error {
		_, err := httpserver.New(httpserver.Deps{
			Tracer: tracing.Disabled(), Logger: discardLogger(),
			HTTP:       config.HTTPConfig{BodyLimitBytes: 1 << 20, RequestTimeout: 5 * time.Second, GlobalRateLimitPerSecond: 1000, PublicBaseURL: testPublicBaseURL, SessionCookieOrigins: []string{testWebOrigin}},
			CORS:       config.CORSConfig{AllowOrigins: []string{"https://example.com"}},
			Routes:     []func(*echo.Group){routes},
			Operations: ops,
			Membership: membership,
		})
		return err
	}
	for name, tc := range map[string]struct {
		ops        []apispec.APIOperation
		routes     func(*echo.Group)
		membership []httpserver.Membership
		want       string // 空表示应该成功
	}{
		"路由不在 spec 里":   {ops, func(g *echo.Group) { g.GET("/extra", handler) }, nil, "GET /v1/extra are not in api/openapi.yaml"},
		"没传声明":          {nil, func(g *echo.Group) { g.GET("/me", handler) }, nil, "GET /v1/me are not in api/openapi.yaml"},
		"注册了会员操作却没有提供方": {ops, func(g *echo.Group) { g.GET("/pro", handler) }, nil, "no module provides membership"},
		"两个提供方": {ops, func(g *echo.Group) { g.GET("/me", handler) },
			[]httpserver.Membership{fakeMembership{}, fakeMembership{}}, "want at most one"},
		// spec 里有会员操作，但本 server 没注册它（模块测试、拆出去的服务）：不要求提供方。
		"只注册了一部分": {ops, func(g *echo.Group) { g.GET("/me", handler); g.POST("/bind", handler) }, nil, ""},
	} {
		err := build(tc.ops, tc.routes, tc.membership...)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: err = %v, want nil", name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: err = %v, want 含 %q", name, err, tc.want)
		}
	}
}
