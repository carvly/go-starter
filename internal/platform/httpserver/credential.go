package httpserver

import (
	"net/http"
	"slices"
	"time"

	"github.com/labstack/echo/v5"

	"app.local/internal/config"
	"app.local/internal/kit/authn"
)

// 前台会话 cookie 的名字。两个名字都要含 "session"：网关的 gateway_auth.lua 按这个子串弱检测是否可能带了会话 cookie。
// https 和本机地址用 __Host- 前缀（必须 Secure、Path=/、不带 Domain，兄弟子域名写不进来）；
// 明文 origin（HTTP_INSECURE_ORIGINS 登记的测试环境）浏览器不保存 Secure cookie，只能用不带前缀的名字。下发和识别用同一个
// 名字：https 部署不认不带前缀的 cookie。
const (
	SessionCookieName      = "__Host-session"
	PlainSessionCookieName = "session"
)

// SessionCookie 是前台会话 cookie 的唯一定义：名字由 HTTP_PUBLIC_BASE_URL 的协议决定，Origins 是
// HTTP_SESSION_COOKIE_ORIGINS（只有这些 origin 的登录请求经 cookie 交付令牌，cookie 凭据的写请求也只接受这些 Origin）。
// 前台 server 用它识别凭据、做 CSRF 检查、清除失效的 cookie；提供前台登录的模块用它下发 cookie。
type SessionCookie struct {
	Name    string
	Secure  bool
	Origins []string
}

// SessionCookieFrom 由前台 server 的配置推出会话 cookie。没配 HTTP_PUBLIC_BASE_URL 时返回零值（不认 cookie），
// 有前台识别器时 New 拒绝启动。
func SessionCookieFrom(h config.HTTPConfig) SessionCookie {
	if h.PublicBaseURL == "" {
		return SessionCookie{}
	}
	if config.IsInsecureOrigin(h.PublicBaseURL) {
		return SessionCookie{Name: PlainSessionCookieName, Origins: slices.Clone(h.SessionCookieOrigins)}
	}
	return SessionCookie{Name: SessionCookieName, Secure: true, Origins: slices.Clone(h.SessionCookieOrigins)}
}

// Delivers 报告这个 Origin 的请求是否经 cookie 交付令牌。
func (s SessionCookie) Delivers(origin string) bool {
	return origin != "" && slices.Contains(s.Origins, origin)
}

// Cookie 返回携带令牌的会话 cookie：httpOnly、SameSite=Strict、Path=/，到会话的绝对过期时间为止。
func (s SessionCookie) Cookie(value string, expiresAt time.Time) *http.Cookie {
	return s.cookie(value, max(int(time.Until(expiresAt).Seconds()), 1))
}

// Clear 返回清除会话 cookie 的 Set-Cookie。
func (s SessionCookie) Clear() *http.Cookie {
	return s.cookie("", -1)
}

func (s SessionCookie) cookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     s.Name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.Secure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   maxAge,
	}
}

// CredentialSource 是本请求凭据的来源。
type CredentialSource int

const (
	// CredentialNone：没带凭据（匿名）。
	CredentialNone CredentialSource = iota
	// CredentialHeader：Authorization 头（App、小程序）。
	CredentialHeader
	// CredentialCookie：会话 cookie（Web）。
	CredentialCookie
)

// Credential 是本请求的凭据。Source 为 CredentialHeader 时 Value 是整个 Authorization 值（认证方案由识别器检查），
// 为 CredentialCookie 时是令牌本身。
type Credential struct {
	Value  string
	Source CredentialSource
}

const (
	credentialKey    = "httpserver.credential"
	sessionCookieKey = "httpserver.session_cookie"
)

type credentialResult struct {
	cred Credential
	err  error
}

// RequestCredential 是"本请求带了什么凭据"的唯一定义，读身份（两种识别器）和登出共用，同一个请求只算一次：
//
//   - 有 Authorization（见 Authorization）：来源 header，两者都有时以它为准；
//   - 否则有值非空的会话 cookie：来源 cookie。同名 cookie 不止一个时返回 authn.ErrInvalidToken（来源仍是 cookie），不猜
//     取哪个；
//   - 两者都没有：零值，匿名。
//
// 来源是 cookie 的写请求在这里做 CSRF 检查（checkCookieOrigin），不通过返回 authn.ErrCrossSiteRequest：任何取用 cookie
// 凭据的地方都绕不过它，不取凭据的操作（支付回调、表单回调）不受影响。
func RequestCredential(c *echo.Context) (Credential, error) {
	if r, ok := c.Get(credentialKey).(credentialResult); ok {
		return r.cred, r.err
	}
	cred, err := requestCredential(c)
	c.Set(credentialKey, credentialResult{cred: cred, err: err})
	return cred, err
}

func requestCredential(c *echo.Context) (Credential, error) {
	sc, _ := c.Get(sessionCookieKey).(SessionCookie)
	cred, err := ParseCredential(c.Request(), sc)
	if cred.Source == CredentialCookie {
		if err := checkCookieOrigin(c.Request(), sc); err != nil {
			return cred, err
		}
	}
	return cred, err
}

// ParseCredential 是凭据的取法：Authorization 优先，其次名为 sc.Name 的会话 cookie（sc 为零值时不认 cookie）；同名非空
// cookie 不止一个时返回 authn.ErrInvalidToken（来源仍是 cookie）。不做 CSRF 检查：前台 server 经 RequestCredential 取用，
// 网关的会话校验端点直接调它，两处对同一个请求的判断不会不一致。
func ParseCredential(req *http.Request, sc SessionCookie) (Credential, error) {
	if v, present := Authorization(req); present {
		return Credential{Value: v, Source: CredentialHeader}, nil
	}
	if sc.Name == "" {
		return Credential{}, nil
	}
	var values []string
	for _, ck := range req.CookiesNamed(sc.Name) {
		if ck.Value != "" {
			values = append(values, ck.Value)
		}
	}
	switch len(values) {
	case 0:
		return Credential{}, nil
	case 1:
		return Credential{Value: values[0], Source: CredentialCookie}, nil
	}
	return Credential{Source: CredentialCookie}, authn.ErrInvalidToken
}

// checkCookieOrigin 是 cookie 凭据写请求的 CSRF 检查：Origin 必须存在且在 HTTP_SESSION_COOKIE_ORIGINS 里，
// Sec-Fetch-Site（若有）是 same-origin 或 same-site。比后台的 sameOrigin 严（后台允许不带 Origin）：浏览器的写请求都带
// Origin，不带的只有非浏览器客户端，它们应该用 Authorization。SameSite=Strict 代替不了它：同站的其它子域名发出的请求
// 也算 same-site。
func checkCookieOrigin(req *http.Request, sc SessionCookie) error {
	switch req.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return nil
	}
	if !sc.Delivers(req.Header.Get(echo.HeaderOrigin)) {
		return authn.ErrCrossSiteRequest
	}
	switch req.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "same-site":
		return nil
	}
	return authn.ErrCrossSiteRequest
}
