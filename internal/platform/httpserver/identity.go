package httpserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"app.local/internal/kit/authn"
	"app.local/internal/kit/logctx"
)

// 每类主体一个类型、一个键：读错了键的 handler 拿到的是零值和 401，
// 而不是把另一类主体的 ID 当成自己的。
const (
	userIdentityKey   = "httpserver.user_identity"
	userIdentifierKey = "httpserver.user_identifier"
)

// UserSession 是已鉴权的前台用户。两种识别器（user 模块的会话识别器、NewGatewayIdentifier）都填全部字段。
type UserSession struct {
	UserID    string
	SessionID string
	AuthTime  time.Time
	AMR       []string
	// ReauthUntil 是最近验证的截止时间（AuthTime + 重新验证窗口），recent_auth 门槛（access.go）只比较它：
	// 窗口长度只有 user 模块知道，拆出去的服务不需要这份配置。
	ReauthUntil time.Time
}

// UserIdentifier 识别本次请求的前台用户：凭据经 RequestCredential 取得，没带凭据（既没有 Authorization 也没有会话
// cookie）返回 ok=false；带了凭据但识别失败返回错误，不降级成匿名。规则见 docs/agents/auth.md 的"前台鉴权"。
type UserIdentifier func(c *echo.Context) (s UserSession, ok bool, err error)

// Authorization 判断请求有没有带 Authorization（RequestCredential 的第一步）：Authorization 头不存在、或每一个值都是空串时
// present 为 false（与网关 gateway_auth.lua 的判断一致）。其余都算带了令牌；有多个 Authorization 头时 value 为空，
// 按格式不对的令牌处理（返回 invalid_token），不能只看第一个值——第一个为空、第二个有令牌的请求会被当成匿名。
func Authorization(r *http.Request) (value string, present bool) {
	values := r.Header.Values(echo.HeaderAuthorization)
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			present = true
		}
	}
	if !present || len(values) != 1 {
		return "", present
	}
	return values[0], true
}

// identityResult 是本次请求的识别结果，第一次读身份时算出、之后复用。
type identityResult struct {
	session UserSession
	ok      bool
	err     error
}

// newUserIdentityMiddleware 只把识别器和会话 cookie 的定义登记进请求上下文，不读令牌、不查会话：令牌在第一次读身份时
// 才校验，不读身份的操作（登录、回调、通用内容）不受令牌好坏影响。
func newUserIdentityMiddleware(id UserIdentifier, cookie SessionCookie) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Set(userIdentifierKey, id)
			c.Set(sessionCookieKey, cookie)
			return next(c)
		}
	}
}

// SetUserSession 记下已识别的用户，并把 user_id 写进日志关联字段。识别成功时由读身份的入口调用；测试用它代替识别器。
func SetUserSession(c *echo.Context, s UserSession) {
	c.Set(userIdentityKey, identityResult{session: s, ok: true})
	setRequestContext(c, logctx.WithUserID(c.Request().Context(), s.UserID))
}

func identifyUser(c *echo.Context) identityResult {
	if r, ok := c.Get(userIdentityKey).(identityResult); ok {
		return r
	}
	id, _ := c.Get(userIdentifierKey).(UserIdentifier)
	if id == nil {
		// 没有提供前台登录的模块，或不是前台 server（后台、内部端口）：一律匿名。
		r := identityResult{}
		c.Set(userIdentityKey, r)
		return r
	}
	keepResponsePrivate(c)
	cred, err := RequestCredential(c)
	if err == nil && cred.Source == CredentialNone {
		r := identityResult{}
		c.Set(userIdentityKey, r)
		return r
	}
	var s UserSession
	var ok bool
	if err == nil {
		s, ok, err = id(c)
	}
	switch {
	case err != nil:
		clearInvalidSessionCookie(c, cred, err)
		r := identityResult{err: err}
		c.Set(userIdentityKey, r)
		return r
	case ok && s.UserID == "":
		r := identityResult{err: errors.New("httpserver: user identifier returned ok without a user id")}
		c.Set(userIdentityKey, r)
		return r
	case ok:
		SetUserSession(c, s)
		return identityResult{session: s, ok: true}
	default:
		r := identityResult{}
		c.Set(userIdentityKey, r)
		return r
	}
}

// clearInvalidSessionCookie 在 cookie 凭据失效时清掉它：httpOnly cookie 前端 JS 删不掉，服务端不清的话，失效的 cookie 会让
// 之后每个读身份的请求都 401。清掉之后浏览器的下一个请求就是匿名请求，和 App 端"清令牌"效果相同。识别结果被缓存，同一
// 请求只下发一次；凭据来自 Authorization 时不下发。
func clearInvalidSessionCookie(c *echo.Context, cred Credential, err error) {
	sessionGone := errors.Is(err, authn.ErrInvalidToken) || errors.Is(err, authn.ErrSessionReplaced)
	if cred.Source != CredentialCookie || !sessionGone {
		return
	}
	sc, _ := c.Get(sessionCookieKey).(SessionCookie)
	c.SetCookie(sc.Clear())
}

// OptionalUserSessionFrom 用于登录可选的操作：没带令牌时 ok 为 false；带了令牌但识别失败返回错误，handler 必须原样
// 返回（丢弃它就是把已登录用户悄悄当成匿名，internal/archtest 禁止）。要取 c.Request().Context() 时先调它：
// 识别成功会换掉请求的 ctx（带上 user_id）。
func OptionalUserSessionFrom(c *echo.Context) (s UserSession, ok bool, err error) {
	r := identifyUser(c)
	return r.session, r.ok, r.err
}

// UserSessionFrom 用于必须登录的操作：没带令牌返回 401 authentication_required，识别失败原样返回错误。取出用户后把需要
// 的字段作为显式参数传给 Service，不把 Echo/JWT 类型带进 domain。
func UserSessionFrom(c *echo.Context) (UserSession, error) {
	r := identifyUser(c)
	if r.err != nil {
		return UserSession{}, r.err
	}
	if !r.ok {
		return UserSession{}, authn.ErrAuthenticationRequired
	}
	return r.session, nil
}

// keepResponsePrivate 让读了身份的响应不进共享缓存：同一个地址的响应因人而异（凭据在 Authorization 或会话 cookie 里，
// 两者都进 Vary）。很多 CDN 不处理 Vary，真正的防线是 private；handler 设了 no-store 时保留，设了 public 时换成 private。
func keepResponsePrivate(c *echo.Context) {
	resp, err := echo.UnwrapResponse(c.Response())
	if err != nil {
		return
	}
	resp.Before(func() {
		h := resp.Header()
		for _, field := range []string{echo.HeaderAuthorization, echo.HeaderCookie} {
			if !slices.ContainsFunc(h.Values(echo.HeaderVary), func(v string) bool {
				return slices.ContainsFunc(strings.Split(v, ","), func(f string) bool {
					return strings.EqualFold(strings.TrimSpace(f), field)
				})
			}) {
				h.Add(echo.HeaderVary, field)
			}
		}
		h.Set(echo.HeaderCacheControl, privateCacheControl(strings.Join(h.Values(echo.HeaderCacheControl), ",")))
	})
}

// privateCacheControl 改写合并后的 Cache-Control（多行先用逗号拼起来）：去掉 public；已有 no-store 或不带字段名的
// private 时不再追加，否则追加 private。private="Set-Cookie" 只限制个别字段，不算。
func privateCacheControl(v string) string {
	var out []string
	private := false
	for d := range strings.SplitSeq(v, ",") {
		d = strings.TrimSpace(d)
		name, _, hasValue := strings.Cut(d, "=")
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "", "public":
			continue
		case "no-store":
			private = true
		case "private":
			private = private || !hasValue
		}
		out = append(out, d)
	}
	if !private {
		out = append(out, "private")
	}
	return strings.Join(out, ", ")
}

const staffSessionKey = "httpserver.staff_session"

// StaffSession 是已登录的后台员工，由后台的会话中间件写入。和 UserSession 是两套独立的
// 键和类型：员工 ID 和用户 ID 都是 UUID，共用一个键时类型系统发现不了混用。
type StaffSession struct {
	StaffID   string
	SessionID string
	// SuperAdmin 为 true 时权限检查直接放行。
	SuperAdmin bool
	// MustChangePassword 为 true 时只放行改密码、登出等少数操作。
	MustChangePassword bool
}

func SetStaffSession(c *echo.Context, s StaffSession) {
	c.Set(staffSessionKey, s)
	setRequestContext(c, logctx.WithStaffID(c.Request().Context(), s.StaffID))
}

// setRequestContext 换掉请求的 ctx：两种主体的身份都只经 SetUserSession、SetStaffSession 写进日志关联字段。
func setRequestContext(c *echo.Context, ctx context.Context) {
	c.SetRequest(c.Request().WithContext(ctx))
}

// StaffSessionFrom 取出已登录的员工；缺失时返回 401。
func StaffSessionFrom(c *echo.Context) (StaffSession, error) {
	s, ok := c.Get(staffSessionKey).(StaffSession)
	if !ok || s.StaffID == "" {
		return StaffSession{}, echo.NewHTTPError(http.StatusUnauthorized, "missing authentication")
	}
	return s, nil
}
