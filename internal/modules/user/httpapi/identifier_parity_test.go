package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/user/domain"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/oauth"
)

// authEnv 是一种鉴权模式下的前台：do 发请求（网关模式经模拟的网关），env.login 登录并返回会话令牌。
type authEnv struct {
	name string
	env  gatewayEnv
	do   func(*testing.T, *http.Request) *httptest.ResponseRecorder
}

// bothAuthModes 是同样配置（同类设备只留一个会话）的会话模式和网关模式。
func bothAuthModes(t *testing.T) []authEnv {
	t.Helper()
	signer, verifier := newAssertionKeys(t)
	gw := newGatewayEnv(t, signer, verifier)
	gw.svc.SetSessionPolicy(domain.NewSlotLimit(1))

	front, svc, fakes, issuer := newFlowServerWith(t, oauth.Registry{"mini-app": {Native: &stubNative{}}, "plain": {Provider: &stubProvider{}}})
	svc.SetSessionPolicy(domain.NewSlotLimit(1))
	session := gatewayEnv{front: front, svc: svc, fakes: fakes, issuer: issuer}
	return []authEnv{
		{"session", session, func(t *testing.T, req *http.Request) *httptest.ResponseRecorder { return doRequest(t, front, req) }},
		{"gateway", gw, gw.do},
	}
}

func getWithAuthorization(path, authorization string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if authorization != "" {
		req.Header.Set(echo.HeaderAuthorization, authorization)
	}
	return req
}

// 两种模式都有的四种情况（没带令牌、有效、无效、被顶掉）结果必须一致；认证方案不区分大小写。
func TestIdentifiers_SessionAndGatewayAgree(t *testing.T) {
	for _, m := range bothAuthModes(t) {
		_, replaced := m.env.login(t, "T1")
		_, valid := m.env.login(t, "T1")
		for _, tc := range []struct {
			name, authorization string
			status              int
			code                string
		}{
			{"没带令牌", "", http.StatusUnauthorized, "authentication_required"},
			{"有效", "Bearer " + valid, http.StatusOK, ""},
			{"有效（小写 bearer）", "bearer " + valid, http.StatusOK, ""},
			{"无效", "Bearer garbage", http.StatusUnauthorized, "invalid_token"},
			{"被顶掉", "Bearer " + replaced, http.StatusUnauthorized, "session_replaced"},
		} {
			rec := m.do(t, getWithAuthorization("/v1/me/sessions", tc.authorization))
			if rec.Code != tc.status || (tc.code != "" && !hasCode(rec, tc.status, tc.code)) {
				t.Errorf("%s %s = %d %s, want %d %s", m.name, tc.name, rec.Code, rec.Body.String(), tc.status, tc.code)
			}
		}
	}
}

// Web 只带会话 cookie：两种模式的结果与 Bearer 一致；失效时响应清掉 cookie；两者都有以 Authorization 为准。
func TestIdentifiers_CookieCredentialAgree(t *testing.T) {
	for _, m := range bothAuthModes(t) {
		_, replaced := m.env.login(t, "T1")
		_, valid := m.env.login(t, "T1")
		for _, tc := range []struct {
			name, authorization, cookie string
			status                      int
			code                        string
			cleared                     bool
		}{
			{"有效 cookie", "", valid, http.StatusOK, "", false},
			{"无效 cookie", "", "garbage", http.StatusUnauthorized, "invalid_token", true},
			{"被顶掉的 cookie", "", replaced, http.StatusUnauthorized, "session_replaced", true},
			{"Bearer 无效、cookie 有效", "Bearer garbage", valid, http.StatusUnauthorized, "invalid_token", false},
			{"Bearer 有效、cookie 无效", "Bearer " + valid, "garbage", http.StatusOK, "", false},
		} {
			req := getWithAuthorization("/v1/me/sessions", tc.authorization)
			req.AddCookie(&http.Cookie{Name: httpserver.SessionCookieName, Value: tc.cookie})
			rec := m.do(t, req)
			if rec.Code != tc.status || (tc.code != "" && !hasCode(rec, tc.status, tc.code)) {
				t.Errorf("%s %s = %d %s, want %d %s", m.name, tc.name, rec.Code, rec.Body.String(), tc.status, tc.code)
			}
			if got := clearsSessionCookie(rec); got != tc.cleared {
				t.Errorf("%s %s：清除 cookie = %v, want %v", m.name, tc.name, got, tc.cleared)
			}
		}
	}
}

func clearsSessionCookie(rec *httptest.ResponseRecorder) bool {
	for _, c := range rec.Result().Cookies() {
		if c.Name == httpserver.SessionCookieName && c.MaxAge < 0 {
			return true
		}
	}
	return false
}

// 不读身份的操作不受令牌好坏影响：带着失效的令牌或 cookie 登录，照常成功（客户端持有令牌时所有请求都带它）。
func TestPublicOperations_IgnoreInvalidCredential(t *testing.T) {
	for _, m := range bothAuthModes(t) {
		for name, set := range map[string]func(*http.Request){
			"Bearer": func(r *http.Request) { r.Header.Set(echo.HeaderAuthorization, "Bearer garbage") },
			"cookie": func(r *http.Request) { r.AddCookie(&http.Cookie{Name: httpserver.SessionCookieName, Value: "garbage"}) },
		} {
			body, _ := json.Marshal(map[string]string{"id_token": "T9"})
			req := httptest.NewRequest(http.MethodPost, "/v1/auth/native/mini-app/login", strings.NewReader(string(body)))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			set(req)
			if rec := m.do(t, req); rec.Code != http.StatusOK {
				t.Errorf("%s 带失效 %s 登录 = %d %s, want 200", m.name, name, rec.Code, rec.Body.String())
			}
		}
	}
}

// 登出按本次请求的凭据吊销会话并清 cookie，幂等；cookie 凭据的跨站登出 403，会话不被吊销。
func TestLogout(t *testing.T) {
	for _, m := range bothAuthModes(t) {
		logout := func(set func(*http.Request)) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodPost, "/v1/auth/session/logout", nil)
			set(req)
			return m.do(t, req)
		}
		sess, token := m.env.login(t, "L1")
		if rec := logout(func(r *http.Request) { r.Header.Set(echo.HeaderAuthorization, "Bearer "+token) }); rec.Code != http.StatusNoContent {
			t.Fatalf("%s Bearer 登出 = %d %s", m.name, rec.Code, rec.Body.String())
		}
		if v, _ := m.env.fakes.Sessions.Get(t.Context(), sess.ID); v.RevokedAt == nil {
			t.Errorf("%s Bearer 登出后会话应被吊销", m.name)
		}

		// 两者都带时 Authorization 为准：只吊销它的会话，cookie 的会话没被吊销，cookie 也不能清（清了就没人能再登出它）。
		headerSess, headerToken := m.env.login(t, "L3")
		cookieSess, cookieToken := m.env.login(t, "L4")
		rec := logout(func(r *http.Request) {
			r.Header.Set(echo.HeaderAuthorization, "Bearer "+headerToken)
			r.AddCookie(&http.Cookie{Name: httpserver.SessionCookieName, Value: cookieToken})
		})
		if rec.Code != http.StatusNoContent || clearsSessionCookie(rec) {
			t.Errorf("%s Bearer + cookie 登出 = %d，清除 cookie = %v，want 204 且不清 cookie", m.name, rec.Code, clearsSessionCookie(rec))
		}
		if v, _ := m.env.fakes.Sessions.Get(t.Context(), headerSess.ID); v.RevokedAt == nil {
			t.Errorf("%s Bearer + cookie 登出后 Authorization 的会话应被吊销", m.name)
		}
		if v, _ := m.env.fakes.Sessions.Get(t.Context(), cookieSess.ID); v.RevokedAt != nil {
			t.Errorf("%s Bearer + cookie 登出不应吊销 cookie 的会话", m.name)
		}

		sess, token = m.env.login(t, "L2")
		withCookie := func(origin string) func(*http.Request) {
			return func(r *http.Request) {
				r.AddCookie(&http.Cookie{Name: httpserver.SessionCookieName, Value: token})
				if origin != "" {
					r.Header.Set(echo.HeaderOrigin, origin)
				}
			}
		}
		for _, origin := range []string{"https://evil.example.com", ""} {
			if rec := logout(withCookie(origin)); !hasCode(rec, http.StatusForbidden, "cross_site_request") {
				t.Errorf("%s 跨站 cookie 登出（Origin=%q）= %d %s, want 403 cross_site_request", m.name, origin, rec.Code, rec.Body.String())
			}
		}
		if v, _ := m.env.fakes.Sessions.Get(t.Context(), sess.ID); v.RevokedAt != nil {
			t.Errorf("%s 跨站登出不应吊销会话", m.name)
		}
		rec = logout(withCookie(testWebOrigin))
		if rec.Code != http.StatusNoContent || !clearsSessionCookie(rec) {
			t.Errorf("%s cookie 登出 = %d，清除 cookie = %v", m.name, rec.Code, clearsSessionCookie(rec))
		}
		if v, _ := m.env.fakes.Sessions.Get(t.Context(), sess.ID); v.RevokedAt == nil {
			t.Errorf("%s cookie 登出后会话应被吊销", m.name)
		}

		for name, set := range map[string]func(*http.Request){
			"没带凭据":      func(*http.Request) {},
			"已失效的令牌":    func(r *http.Request) { r.Header.Set(echo.HeaderAuthorization, "Bearer "+token) },
			"格式不对的令牌":   func(r *http.Request) { r.Header.Set(echo.HeaderAuthorization, "Bearer garbage") },
			"不是 Bearer": func(r *http.Request) { r.Header.Set(echo.HeaderAuthorization, "Basic x") },
		} {
			if rec := logout(set); rec.Code != http.StatusNoContent {
				t.Errorf("%s 登出（%s）= %d %s, want 204", m.name, name, rec.Code, rec.Body.String())
			}
		}
	}
}

// 踢掉当前会话、注销结束了 cookie 里的会话：响应清掉 cookie（httpOnly，前端删不掉）。凭据来自 Authorization 时
// cookie 里的会话不是这一个，踢掉当前会话不清。
func TestEndedCookieSession_ClearsCookie(t *testing.T) {
	for _, m := range bothAuthModes(t) {
		send := func(method, path string, set func(*http.Request)) *httptest.ResponseRecorder {
			req := httptest.NewRequest(method, path, nil)
			set(req)
			return m.do(t, req)
		}
		withCookie := func(token string) func(*http.Request) {
			return func(r *http.Request) {
				r.AddCookie(&http.Cookie{Name: httpserver.SessionCookieName, Value: token})
				r.Header.Set(echo.HeaderOrigin, testWebOrigin)
			}
		}

		sess, token := m.env.login(t, "E1")
		rec := send(http.MethodDelete, "/v1/me/sessions/"+sess.ID, withCookie(token))
		if rec.Code != http.StatusNoContent || !clearsSessionCookie(rec) {
			t.Errorf("%s cookie 踢掉当前会话 = %d %s，清除 cookie = %v，want 204 且清", m.name, rec.Code, rec.Body.String(), clearsSessionCookie(rec))
		}

		sess, token = m.env.login(t, "E2")
		rec = send(http.MethodDelete, "/v1/me/sessions/"+sess.ID, func(r *http.Request) {
			r.Header.Set(echo.HeaderAuthorization, "Bearer "+token)
		})
		if rec.Code != http.StatusNoContent || clearsSessionCookie(rec) {
			t.Errorf("%s Bearer 踢掉当前会话 = %d %s，清除 cookie = %v，want 204 且不清", m.name, rec.Code, rec.Body.String(), clearsSessionCookie(rec))
		}

		_, token = m.env.login(t, "E3")
		rec = send(http.MethodDelete, "/v1/me", withCookie(token))
		if rec.Code != http.StatusNoContent || !clearsSessionCookie(rec) {
			t.Errorf("%s cookie 注销 = %d %s，清除 cookie = %v，want 204 且清", m.name, rec.Code, rec.Body.String(), clearsSessionCookie(rec))
		}
	}
}

// 踢掉同账号的另一个会话时，cookie 里的当前会话还在，不清 cookie。
func TestRevokeOtherSession_KeepsCookie(t *testing.T) {
	front, _, fakes, _ := newFlowServerWith(t, oauth.Registry{"mini-app": {Native: &stubNative{}}})
	env := gatewayEnv{front: front, fakes: fakes}
	other, _ := env.login(t, "K1")
	_, token := env.login(t, "K1")
	req := httptest.NewRequest(http.MethodDelete, "/v1/me/sessions/"+other.ID, nil)
	req.AddCookie(&http.Cookie{Name: httpserver.SessionCookieName, Value: token})
	req.Header.Set(echo.HeaderOrigin, testWebOrigin)
	rec := doRequest(t, front, req)
	if rec.Code != http.StatusNoContent || clearsSessionCookie(rec) {
		t.Errorf("cookie 踢掉别的会话 = %d %s，清除 cookie = %v，want 204 且不清", rec.Code, rec.Body.String(), clearsSessionCookie(rec))
	}
}
