package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v5"

	"app.local/internal/modules/user/domain"
	"app.local/internal/modules/user/httpapi"
	"app.local/internal/platform/crypto"
	"app.local/internal/platform/httpserver"
)

// authenticator 是 SessionAuthenticator 的内存实现；err 非空时 Authenticate 总是返回它。
type authenticator struct {
	sessions map[string]*domain.Session
	err      error
}

func (a authenticator) Authenticate(_ context.Context, sid string) (*domain.Session, error) {
	if a.err != nil {
		return nil, a.err
	}
	if s, ok := a.sessions[sid]; ok {
		return s, nil
	}
	return nil, domain.ErrInvalidToken
}

func sessionIdentifier(a authenticator, kid, key string, additional map[string]string) httpserver.UserIdentifier {
	return httpapi.NewSessionIdentifier(httpapi.SessionAuthConfig{
		Sessions: a, KeyID: kid, Key: []byte(key), AdditionalKeys: additional, ReauthWindow: 10 * time.Minute,
	})
}

// identify 用识别器识别一个只带 authorization 的请求。
func identify(id httpserver.UserIdentifier, authorization string) (*echo.Context, httpserver.UserSession, bool, error) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if authorization != "" {
		req.Header.Set(echo.HeaderAuthorization, authorization)
	}
	c := echo.New().NewContext(req, httptest.NewRecorder())
	s, ok, err := id(c)
	return c, s, ok, err
}

func TestSessionIdentifier_ValidTokenCarriesFullIdentity(t *testing.T) {
	authTime := time.Now().Add(-time.Minute)
	sess := &domain.Session{ID: "sid-1", UserID: "user-1", AuthTime: authTime, AMR: []string{"wechat"}}
	id := sessionIdentifier(authenticator{sessions: map[string]*domain.Session{"sid-1": sess}}, "kid", "secret", nil)

	token, err := crypto.NewTokenIssuer("secret", "kid").Issue("user-1", "sid-1", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// 认证方案按 RFC 9110 不区分大小写。
	for _, scheme := range []string{"Bearer", "bearer", "BEARER"} {
		_, got, ok, err := identify(id, scheme+" "+token)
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
	id := sessionIdentifier(authenticator{sessions: map[string]*domain.Session{"sid-1": {ID: "sid-1", UserID: "user-1"}}}, "kid", "secret", nil)
	token, _ := crypto.NewTokenIssuer("secret", "kid").Issue("user-1", "sid-1", time.Now().Add(time.Hour))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Add(echo.HeaderAuthorization, "")
	req.Header.Add(echo.HeaderAuthorization, "Bearer "+token)
	if _, ok, err := id(echo.New().NewContext(req, httptest.NewRecorder())); ok || !errors.Is(err, domain.ErrInvalidToken) {
		t.Errorf("= %v %v, want invalid_token", ok, err)
	}
}

// 只有没带令牌（Authorization 不存在或为空）才是匿名，不查会话。
func TestSessionIdentifier_NoTokenIsAnonymous(t *testing.T) {
	id := sessionIdentifier(authenticator{err: errors.New("不应该查会话")}, "kid", "secret", nil)
	_, s, ok, err := identify(id, "")
	if err != nil || ok || s.UserID != "" {
		t.Errorf("= %+v %v %v, want 匿名", s, ok, err)
	}
}

func TestSessionIdentifier_Rejects(t *testing.T) {
	issuer := crypto.NewTokenIssuer("secret", "kid")
	valid, err := issuer.Issue("user-1", "sid-1", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	otherIssuer := jwt.NewWithClaims(jwt.SigningMethodHS256, crypto.AccessClaims{
		SID: "sid-1",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "someone-else",
			Subject:   "user-1",
			Audience:  jwt.ClaimStrings{crypto.Audience},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	})
	otherIssuer.Header["kid"] = "kid"
	wrongIss, err := otherIssuer.SignedString([]byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	noSID, err := issuer.Issue("user-1", "", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	dbDown := errors.New("connection refused")
	tests := []struct {
		name     string
		authz    string
		sessions map[string]*domain.Session
		authErr  error
		want     error
	}{
		{"不是 Bearer", "Basic abc", map[string]*domain.Session{"sid-1": {}}, nil, domain.ErrInvalidToken},
		{"Bearer 后面为空", "Bearer ", map[string]*domain.Session{"sid-1": {}}, nil, domain.ErrInvalidToken},
		{"只有方案", "Bearer", map[string]*domain.Session{"sid-1": {}}, nil, domain.ErrInvalidToken},
		{"签名不对", "Bearer " + valid + "x", map[string]*domain.Session{"sid-1": {}}, nil, domain.ErrInvalidToken},
		{"iss 不对", "Bearer " + wrongIss, map[string]*domain.Session{"sid-1": {}}, nil, domain.ErrInvalidToken},
		{"token 里没有 sid", "Bearer " + noSID, map[string]*domain.Session{"sid-1": {}}, nil, domain.ErrInvalidToken},
		{"会话不存在", "Bearer " + valid, map[string]*domain.Session{}, nil, domain.ErrInvalidToken},
		{"会话被新登录顶掉", "Bearer " + valid, nil, domain.ErrSessionReplaced, domain.ErrSessionReplaced},
		// 查库失败也拒绝，但不翻译成 401：渲染成 500，客户端不会因为服务端故障清掉令牌。
		{"查库失败", "Bearer " + valid, nil, dbDown, dbDown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := sessionIdentifier(authenticator{sessions: tt.sessions, err: tt.authErr}, "kid", "secret", nil)
			_, _, ok, err := identify(id, tt.authz)
			if !errors.Is(err, tt.want) || ok {
				t.Fatalf("ok = %v error = %v, want %v", ok, err, tt.want)
			}
		})
	}
}

func TestSessionIdentifier_KeyRotation_OldKeyStillVerifiable(t *testing.T) {
	oldToken, err := crypto.NewTokenIssuer("old-secret", "kid-old").Issue("user-1", "sid-1", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	id := sessionIdentifier(authenticator{sessions: map[string]*domain.Session{"sid-1": {ID: "sid-1", UserID: "user-1"}}}, "kid-new", "new-secret", map[string]string{"kid-old": "old-secret"})
	_, s, ok, err := identify(id, "Bearer "+oldToken)
	if err != nil || !ok || s.UserID != "user-1" {
		t.Errorf("= %+v %v %v, want user-1", s, ok, err)
	}
}

func handlerFor(called *bool) echo.HandlerFunc {
	return func(c *echo.Context) error {
		*called = true
		return c.NoContent(http.StatusOK)
	}
}

func TestRequireRecentAuth_Window(t *testing.T) {
	tests := []struct {
		name     string
		authTime time.Time
		wantCode int
	}{
		{"刚验证过，放行", time.Now(), http.StatusOK},
		{"超过窗口，拒绝", time.Now().Add(-11 * time.Minute), http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sess := &domain.Session{ID: "sid-1", UserID: "user-1", AuthTime: tt.authTime}
			id := sessionIdentifier(authenticator{sessions: map[string]*domain.Session{"sid-1": sess}}, "kid", "secret", nil)
			token, err := crypto.NewTokenIssuer("secret", "kid").Issue("user-1", "sid-1", time.Now().Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			c, s, ok, err := identify(id, "Bearer "+token)
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			httpserver.SetUserSession(c, s)
			called := false
			err = httpserver.NewRequireRecentAuth()(handlerFor(&called))(c)
			if tt.wantCode == http.StatusOK && err != nil {
				t.Errorf("error = %v, want nil", err)
			}
			if tt.wantCode == http.StatusForbidden && !errors.Is(err, domain.ErrReauthRequired) {
				t.Errorf("error = %v, want ErrReauthRequired", err)
			}
		})
	}
}
