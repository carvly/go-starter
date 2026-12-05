package httpapi

import (
	"net/http"
	"time"

	"github.com/labstack/echo/v5"
)

// 浏览器授权流程的绑定 cookie 名是 oauth_b_<state 前 8 位>，同时进行的多个流程
// 互不覆盖；refresh token cookie 只在 /v1/auth/session 下发送（见 internal/modules/user/docs/user.md 的"会话"）。
const (
	bindingCookiePrefix = "oauth_b_"
	refreshCookieName   = "refresh_token"
	bindingCookiePath   = "/v1/auth/oauth"
	refreshCookiePath   = "/v1/auth/session"
)

func bindingCookieName(statePrefix8 string) string {
	return bindingCookiePrefix + statePrefix8
}

// cookieJar 按下发 cookie 的 origin（USER_PUBLIC_BASE_URL）的协议设置 cookie。https 和本机地址带 Secure；明文 origin
// （HTTP_INSECURE_ORIGINS 登记的测试环境，见 config.IsInsecureOrigin）不带——浏览器不保存明文下发的 Secure cookie。
type cookieJar struct {
	plainHTTP bool
}

func (j cookieJar) setBinding(c *echo.Context, statePrefix8, value string, expires time.Duration) {
	c.SetCookie(j.binding(bindingCookieName(statePrefix8), value, int(expires.Seconds())))
}

func (j cookieJar) clearBinding(c *echo.Context, statePrefix8 string) {
	c.SetCookie(j.binding(bindingCookieName(statePrefix8), "", -1))
}

// setRefresh 把 refresh token 放进 httpOnly + Secure + SameSite=Strict 的 cookie，Path 限到 /v1/auth/session，
// 页面 JS 接触不到。
func (j cookieJar) setRefresh(c *echo.Context, value string, expiresAt time.Time) {
	c.SetCookie(j.refresh(value, expiresAt))
}

func (j cookieJar) clearRefresh(c *echo.Context) {
	c.SetCookie(j.refresh("", time.Unix(0, 0)))
}

func (j cookieJar) refresh(value string, expiresAt time.Time) *http.Cookie {
	return &http.Cookie{
		Name:     refreshCookieName,
		Value:    value,
		Path:     refreshCookiePath,
		HttpOnly: true,
		Secure:   !j.plainHTTP,
		SameSite: http.SameSiteStrictMode,
		Expires:  expiresAt,
	}
}

func (j cookieJar) binding(name, value string, maxAge int) *http.Cookie {
	// 第三方跳回是跨站请求（Apple 的跨站 POST 连 Lax 都不会带），必须 None。None 要求 Secure，明文 origin 上只能退到 Lax：
	// 跨站的顶层 GET 跳回（微信）照常带上，Apple 的跨站 POST 带不上——Apple 本来也只接受 https 的回调地址。
	sameSite := http.SameSiteNoneMode
	if j.plainHTTP {
		sameSite = http.SameSiteLaxMode
	}
	return &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     bindingCookiePath,
		HttpOnly: true,
		Secure:   !j.plainHTTP,
		SameSite: sameSite,
		MaxAge:   maxAge,
	}
}

func bindingCookieValue(c *echo.Context, statePrefix8 string) (string, bool) {
	return cookieValue(c, bindingCookieName(statePrefix8))
}

func refreshCookieValue(c *echo.Context) (string, bool) {
	return cookieValue(c, refreshCookieName)
}

func cookieValue(c *echo.Context, name string) (string, bool) {
	cookie, err := c.Cookie(name)
	if err != nil || cookie.Value == "" {
		return "", false
	}
	return cookie.Value, true
}
