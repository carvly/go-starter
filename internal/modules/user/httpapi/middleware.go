package httpapi

import (
	"context"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"app.local/internal/kit/authn"
	"app.local/internal/modules/user/domain"
	"app.local/internal/platform/httpserver"
)

// SessionAuthenticator 是会话识别器对 Service 的唯一要求，domain.Service 实现它。
type SessionAuthenticator interface {
	Authenticate(ctx context.Context, token string) (*domain.Session, error)
}

// SessionAuthConfig 是按会话令牌校验会话需要的全部配置：会话识别器和网关的校验端点共用。
type SessionAuthConfig struct {
	Sessions SessionAuthenticator
	// ReauthWindow 是重新验证的有效窗口：UserSession.ReauthUntil = AuthTime + ReauthWindow。
	ReauthWindow time.Duration
}

// sessionAuth 是"取令牌 → 按摘要查会话"这一段：会话识别器和校验端点调用同一个实现，两种鉴权模式对同一个令牌的判断
// 不会不一致。
type sessionAuth struct {
	sessions     SessionAuthenticator
	reauthWindow time.Duration
}

func newSessionAuth(cfg SessionAuthConfig) sessionAuth {
	return sessionAuth{sessions: cfg.Sessions, reauthWindow: cfg.ReauthWindow}
}

// authenticate 校验凭据（调用方已排除"没带凭据"）。来源是 Authorization 时认证方案按 RFC 9110 不区分大小写，方案不是
// Bearer 或令牌为空返回 authn.ErrInvalidToken；令牌或会话失效返回 authn.ErrInvalidToken，会话被顶掉返回
// authn.ErrSessionReplaced，查询失败原样返回（500）。
func (a sessionAuth) authenticate(ctx context.Context, cred httpserver.Credential) (httpserver.UserSession, error) {
	token := sessionToken(cred)
	if token == "" {
		return httpserver.UserSession{}, authn.ErrInvalidToken
	}
	sess, err := a.sessions.Authenticate(ctx, token)
	if err != nil {
		return httpserver.UserSession{}, err
	}
	s := httpserver.UserSession{UserID: sess.UserID, SessionID: sess.ID, AuthTime: sess.AuthTime, AMR: sess.AMR}
	if !sess.AuthTime.IsZero() {
		s.ReauthUntil = sess.AuthTime.Add(a.reauthWindow)
	}
	return s, nil
}

// sessionToken 从凭据里取出会话令牌：cookie 的值就是令牌，Authorization 要是 Bearer 方案；取不出时返回空串。
func sessionToken(cred httpserver.Credential) string {
	if cred.Source == httpserver.CredentialCookie {
		return cred.Value
	}
	scheme, token, _ := strings.Cut(cred.Value, " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

// NewSessionIdentifier 是默认的前台用户识别器（按会话令牌查会话）：会话已吊销、已过期、空闲超时或账号非 active 立即
// 失效（每次识别查会话，不加缓存），返回 401 invalid_token，被新登录顶掉的返回 401 session_replaced；查询失败也拒绝，
// 但返回 500：客户端只在 401 时清掉令牌，服务端故障不会把用户登出。凭据经 httpserver.RequestCredential 取（Authorization
// 或会话 cookie），没带是匿名。网关鉴权模式下换成 httpserver.NewGatewayIdentifier。
func NewSessionIdentifier(cfg SessionAuthConfig) httpserver.UserIdentifier {
	auth := newSessionAuth(cfg)
	return func(c *echo.Context) (httpserver.UserSession, bool, error) {
		cred, err := httpserver.RequestCredential(c)
		if err != nil {
			return httpserver.UserSession{}, false, err
		}
		if cred.Source == httpserver.CredentialNone {
			return httpserver.UserSession{}, false, nil
		}
		s, err := auth.authenticate(c.Request().Context(), cred)
		if err != nil {
			return httpserver.UserSession{}, false, err
		}
		return s, true, nil
	}
}
