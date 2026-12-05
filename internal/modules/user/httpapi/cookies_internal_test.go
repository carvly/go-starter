package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
)

// cookie 的 Secure 跟下发它的 origin 走：默认（https、本机地址）一律带；只有明文 origin 才不带，绑定 cookie 随之退到 Lax
// （SameSite=None 要求 Secure）。
func TestCookieJar(t *testing.T) {
	set := func(j cookieJar) map[string]*http.Cookie {
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/", nil), rec)
		j.setRefresh(c, "r", time.Now().Add(time.Hour))
		j.setBinding(c, "abcdefgh", "b", time.Minute)
		out := map[string]*http.Cookie{}
		for _, ck := range rec.Result().Cookies() {
			out[ck.Name] = ck
		}
		return out
	}
	t.Run("零值：Secure，绑定 cookie SameSite=None", func(t *testing.T) {
		got := set(cookieJar{})
		if r := got[refreshCookieName]; r == nil || !r.Secure || r.SameSite != http.SameSiteStrictMode || !r.HttpOnly {
			t.Errorf("refresh = %+v", r)
		}
		if b := got[bindingCookieName("abcdefgh")]; b == nil || !b.Secure || b.SameSite != http.SameSiteNoneMode || !b.HttpOnly {
			t.Errorf("binding = %+v", b)
		}
	})
	t.Run("明文 origin：不带 Secure，绑定 cookie SameSite=Lax", func(t *testing.T) {
		got := set(cookieJar{plainHTTP: true})
		if r := got[refreshCookieName]; r == nil || r.Secure || r.SameSite != http.SameSiteStrictMode || !r.HttpOnly {
			t.Errorf("refresh = %+v", r)
		}
		if b := got[bindingCookieName("abcdefgh")]; b == nil || b.Secure || b.SameSite != http.SameSiteLaxMode || !b.HttpOnly {
			t.Errorf("binding = %+v", b)
		}
	})
}
