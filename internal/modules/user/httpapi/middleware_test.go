package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/user/domain"
	"app.local/internal/modules/user/httpapi"
	"app.local/internal/platform/httpserver"
)

// authenticator 是 SessionAuthenticator 的内存实现，按令牌查会话；err 非空时 Authenticate 总是返回它。
type authenticator struct {
	sessions map[string]*domain.Session
	err      error
}

func (a authenticator) Authenticate(_ context.Context, token string) (*domain.Session, error) {
	if a.err != nil {
		return nil, a.err
	}
	if s, ok := a.sessions[token]; ok {
		return s, nil
	}
	return nil, domain.ErrInvalidToken
}

func sessionIdentifier(a authenticator) httpserver.UserIdentifier {
	return httpapi.NewSessionIdentifier(httpapi.SessionAuthConfig{Sessions: a, ReauthWindow: 10 * time.Minute})
}

// identify 用识别器识别一个只带 authorization 的请求。
func identify(id httpserver.UserIdentifier, authorization string) (httpserver.UserSession, bool, error) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if authorization != "" {
		req.Header.Set(echo.HeaderAuthorization, authorization)
	}
	return id(echo.New().NewContext(req, httptest.NewRecorder()))
}

func TestSessionIdentifier_ValidTokenCarriesFullIdentity(t *testing.T) {
	authTime := time.Now().Add(-time.Minute)
	sess := &domain.Session{ID: "sid-1", UserID: "user-1", AuthTime: authTime, AMR: []string{"wechat"}}
	id := sessionIdentifier(authenticator{sessions: map[string]*domain.Session{"tok-1": sess}})
	// 认证方案按 RFC 9110 不区分大小写。
	for _, scheme := range []string{"Bearer", "bearer", "BEARER"} {
		got, ok, err := identify(id, scheme+" tok-1")
		if err != nil || !ok {
			t.Fatalf("%s: ok = %v err = %v", scheme, ok, err)
		}
		if got.UserID != "user-1" || got.SessionID != "sid-1" || !got.AuthTime.Equal(authTime) || len(got.AMR) != 1 || got.AMR[0] != "wechat" ||
			!got.ReauthUntil.Equal(authTime.Add(10*time.Minute)) {
			t.Errorf("%s: UserSession = %+v", scheme, got)
		}
	}
}

// 第一个 Authorization 为空、第二个是有效令牌：带了令牌但格式不对，invalid_token，不是匿名。
func TestSessionIdentifier_MultipleAuthorizationHeadersAreInvalid(t *testing.T) {
	id := sessionIdentifier(authenticator{sessions: map[string]*domain.Session{"tok-1": {ID: "sid-1", UserID: "user-1"}}})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Add(echo.HeaderAuthorization, "")
	req.Header.Add(echo.HeaderAuthorization, "Bearer tok-1")
	if _, ok, err := id(echo.New().NewContext(req, httptest.NewRecorder())); ok || !errors.Is(err, domain.ErrInvalidToken) {
		t.Errorf("= %v %v, want invalid_token", ok, err)
	}
}

// 只有没带凭据才是匿名，不查会话。
func TestSessionIdentifier_NoTokenIsAnonymous(t *testing.T) {
	id := sessionIdentifier(authenticator{err: errors.New("不应该查会话")})
	s, ok, err := identify(id, "")
	if err != nil || ok || s.UserID != "" {
		t.Errorf("= %+v %v %v, want 匿名", s, ok, err)
	}
}

func TestSessionIdentifier_Rejects(t *testing.T) {
	dbDown := errors.New("connection refused")
	valid := map[string]*domain.Session{"tok-1": {ID: "sid-1", UserID: "user-1"}}
	tests := []struct {
		name     string
		authz    string
		sessions map[string]*domain.Session
		authErr  error
		want     error
	}{
		{"不是 Bearer", "Basic tok-1", valid, nil, domain.ErrInvalidToken},
		{"Bearer 后面为空", "Bearer ", valid, nil, domain.ErrInvalidToken},
		{"只有方案", "Bearer", valid, nil, domain.ErrInvalidToken},
		{"令牌不对", "Bearer tok-1x", valid, nil, domain.ErrInvalidToken},
		{"会话被新登录顶掉", "Bearer tok-1", nil, domain.ErrSessionReplaced, domain.ErrSessionReplaced},
		// 查库失败也拒绝，但不翻译成 401：渲染成 500，客户端不会因为服务端故障清掉令牌。
		{"查库失败", "Bearer tok-1", nil, dbDown, dbDown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := sessionIdentifier(authenticator{sessions: tt.sessions, err: tt.authErr})
			_, ok, err := identify(id, tt.authz)
			if !errors.Is(err, tt.want) || ok {
				t.Fatalf("ok = %v error = %v, want %v", ok, err, tt.want)
			}
		})
	}
}

// 前台 server 的 recent_auth 门槛只比较 ReauthUntil（httpserver 的 access.go）；这里验证会话识别器按 USER_REAUTH_WINDOW
// 算出它。
func TestSessionIdentifier_ReauthUntilFollowsWindow(t *testing.T) {
	tests := []struct {
		name     string
		authTime time.Time
		fresh    bool
	}{
		{"刚验证过", time.Now(), true},
		{"超过窗口", time.Now().Add(-11 * time.Minute), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sess := &domain.Session{ID: "sid-1", UserID: "user-1", AuthTime: tt.authTime}
			id := sessionIdentifier(authenticator{sessions: map[string]*domain.Session{"tok-1": sess}})
			s, ok, err := identify(id, "Bearer tok-1")
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			if fresh := time.Now().Before(s.ReauthUntil); fresh != tt.fresh {
				t.Errorf("ReauthUntil = %v, fresh = %v, want %v", s.ReauthUntil, fresh, tt.fresh)
			}
		})
	}
}
