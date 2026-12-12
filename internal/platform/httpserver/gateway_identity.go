package httpserver

import (
	"errors"
	"time"

	"github.com/labstack/echo/v5"

	"app.local/internal/kit/authn"
	"app.local/internal/platform/crypto"
)

// 网关鉴权的两个请求头：网关调 user 服务的校验端点后，把结果放进其中一个转给后端（docs/agents/auth.md 的
// "网关鉴权"）。网关先清掉客户端带来的同名头；客户端直连时伪造的断言验不过签名。
const (
	// HeaderAuthAssertion 是 user 服务签发的身份断言（ES256 JWT）。
	HeaderAuthAssertion = "X-Auth-Assertion"
	// HeaderAuthStatus 是会话校验没通过的原因（invalid_token、session_replaced），不签名：伪造它只能让自己被拒绝。
	HeaderAuthStatus = "X-Auth-Status"
)

// errGatewayDidNotAuthenticate：请求带了 Authorization，却既没有断言也没有 X-Auth-Status，说明这个请求没经过网关的
// 鉴权 Lua（某个 location 漏挂了 access_by_lua，或绕过网关直连），是部署配置错误。
var errGatewayDidNotAuthenticate = errors.New("httpserver: gateway did not authenticate this request " +
	"(Authorization present but no X-Auth-Assertion / X-Auth-Status): check access_by_lua on this location")

// NewGatewayIdentifier 是网关鉴权模式下的前台用户识别器：验证网关转来的身份断言。拆出去、没有 user 模块代码的服务
// 也用它，所以放在 platform，只认识断言格式，不认识任何模块。有没有带令牌以后端收到的 Authorization 为准，不以有没有
// 断言为准：网关原样转发 Authorization，漏挂 Lua 时带有效令牌的请求同样没有断言，按"没有断言"判匿名会把已登录用户
// 悄悄当成匿名。
//
//   - 没有 Authorization：匿名；
//   - 断言有效：有身份（字段齐全，† 操作可用）；
//   - 没有断言：按 X-Auth-Status 返回 401 session_replaced，其余 401 invalid_token；X-Auth-Status 也没有时是网关没处理
//     这个请求，503 auth_unavailable（返回 401 会让客户端清令牌，一个部署配置错误就把用户登出）；
//   - 带了断言但验不过（kid 不认识、签名不对、过期、格式不符）：503 auth_unavailable。网关先清掉客户端带来的断言，
//     经网关到达的断言一定是 user 服务签的，验不过只能是服务端的问题（密钥轮换漏配、公钥贴错、时钟偏差）。
func NewGatewayIdentifier(v *crypto.AssertionVerifier) UserIdentifier {
	if v == nil {
		panic("httpserver: NewGatewayIdentifier: verifier is nil")
	}
	return func(c *echo.Context) (UserSession, bool, error) {
		if _, present := Authorization(c.Request()); !present {
			return UserSession{}, false, nil
		}
		h := c.Request().Header
		token := h.Get(HeaderAuthAssertion)
		if token == "" {
			switch h.Get(HeaderAuthStatus) {
			case "":
				return UserSession{}, false, errors.Join(authn.ErrAuthUnavailable, errGatewayDidNotAuthenticate)
			case authn.ErrSessionReplaced.Code:
				return UserSession{}, false, authn.ErrSessionReplaced
			default:
				return UserSession{}, false, authn.ErrInvalidToken
			}
		}
		a, err := v.Verify(token)
		if err != nil {
			return UserSession{}, false, errors.Join(authn.ErrAuthUnavailable, err)
		}
		return UserSession{
			UserID: a.UserID, SessionID: a.SessionID, AuthTime: a.AuthTime, AMR: a.AMR, ReauthUntil: a.ReauthUntil,
		}, true, nil
	}
}

// NewRequireUser 保护必须登录的操作：在 handler 之前（早于请求体绑定）拒绝匿名和无效令牌。两种鉴权模式的差异只在
// 识别器里。业务模块经 Deps 从提供前台登录的模块拿到它（user.Module.Middleware），不直接调用（internal/archtest 强制）。
func NewRequireUser() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if _, err := UserSessionFrom(c); err != nil {
				return err
			}
			return next(c)
		}
	}
}

// NewRequireRecentAuth 保护 † 操作（绑定/解绑、注销等）：要求最近验证过身份（UserSession.ReauthUntil 未过）。
// 挂在 NewRequireUser 之后；两种识别器都填 ReauthUntil，行为相同。
func NewRequireRecentAuth() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			s, err := UserSessionFrom(c)
			if err != nil {
				return err
			}
			if s.ReauthUntil.IsZero() || !time.Now().Before(s.ReauthUntil) {
				return authn.ErrReauthRequired
			}
			return next(c)
		}
	}
}
