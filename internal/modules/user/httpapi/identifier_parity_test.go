package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/user/domain"
	"app.local/internal/platform/oauth"
)

// authEnv 是一种鉴权模式下的前台：do 发请求（网关模式经模拟的网关），login 登录并返回 access token。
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

// 不读身份的操作不受令牌好坏影响：access token 过期后带着它刷新，刷新照常成功（客户端持有令牌时所有请求都带它）。
func TestRefresh_WithExpiredAccessTokenSucceeds(t *testing.T) {
	for _, m := range bothAuthModes(t) {
		rec := nativeLoginWith(t, m.env.front, "mini-app", map[string]string{"id_token": "T1"}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s 登录 = %d %s", m.name, rec.Code, rec.Body.String())
		}
		var tokens map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &tokens)
		family, _, _ := strings.Cut(tokens["refresh_token"].(string), ".")
		sess, err := m.env.fakes.Sessions.GetByFamily(t.Context(), family)
		if err != nil {
			t.Fatal(err)
		}
		expired, err := m.env.issuer.Issue(sess.UserID, sess.ID, time.Now().Add(-time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(map[string]string{"refresh_token": tokens["refresh_token"].(string)})
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/session/refresh", strings.NewReader(string(body)))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+expired)
		if rec := m.do(t, req); rec.Code != http.StatusOK {
			t.Errorf("%s 带过期令牌刷新 = %d %s, want 200", m.name, rec.Code, rec.Body.String())
		}
	}
}
