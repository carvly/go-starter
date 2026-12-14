package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/user/domain"
	"app.local/internal/modules/user/domain/domaintest"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/oauth"
)

func accountCreated(t *testing.T, rec *httptest.ResponseRecorder) bool {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	v, ok := body["account_created"].(bool)
	if !ok {
		t.Fatalf("响应没有 account_created：%s", rec.Body.String())
	}
	return v
}

func signupSourceOf(t *testing.T, fakes *domaintest.Fakes, subject string) string {
	t.Helper()
	for _, u := range fakes.Users.UsersList() {
		idns, err := fakes.Identities.ListByUser(t.Context(), u.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, idn := range idns {
			if idn.Subject == subject {
				return u.SignupSource
			}
		}
	}
	t.Fatalf("没有 subject 为 %q 的账号", subject)
	return ""
}

// 原生登录：格式不合法的来源在校验凭证之前拒绝（nonce 还能用）；新建账号时写入声明的来源并返回 account_created=true；
// 已有账号登录返回 false，来源不变；没有声明或没有登记的值记为 direct，登录照常成功。
func TestNativeLogin_SignupSourceAndAccountCreated(t *testing.T) {
	app := &stubNative{caps: oauth.NativeCapabilities{Nonce: true}}
	e, svc, fakes, _ := newFlowServerWith(t, oauth.Registry{"oidc-app": {Native: app}})
	svc.AddSignupSources("invite", "invite_link", "invite_poster")
	login := func(idToken, source string) *httptest.ResponseRecorder {
		t.Helper()
		_, nonce := issueNonce(t, e, "oidc-app")
		body := map[string]string{"id_token": idToken, "nonce": nonce, "device_class": "phone"}
		if source != "" {
			body["signup_source"] = source
		}
		return nativeLogin(t, e, "oidc-app", body)
	}

	_, nonce := issueNonce(t, e, "oidc-app")
	for _, bad := range []string{"Invite_link", "1invite", "invite-link", strings.Repeat("a", 65)} {
		body := map[string]string{"id_token": "T1", "nonce": nonce, "device_class": "phone", "signup_source": bad}
		if rec := nativeLogin(t, e, "oidc-app", body); !hasCode(rec, http.StatusBadRequest, "signup_source_invalid") {
			t.Errorf("signup_source=%q: %d %s, want 400 signup_source_invalid", bad, rec.Code, rec.Body.String())
		}
	}
	if app.cred != (oauth.NativeCredential{}) || len(fakes.Users.UsersList()) != 0 {
		t.Fatalf("来源格式不合法时不应校验凭证或建号：cred=%+v", app.cred)
	}
	rec := nativeLogin(t, e, "oidc-app", map[string]string{"id_token": "T1", "nonce": nonce, "device_class": "phone", "signup_source": "invite_link"})
	if rec.Code != http.StatusOK || !accountCreated(t, rec) {
		t.Fatalf("修正后用同一个 nonce 登录 = %d %s, want 200 account_created=true", rec.Code, rec.Body.String())
	}
	if got := signupSourceOf(t, fakes, "sub-T1"); got != "invite_link" {
		t.Errorf("signup_source = %q, want invite_link", got)
	}

	if rec := login("T1", "invite_poster"); rec.Code != http.StatusOK || accountCreated(t, rec) {
		t.Errorf("已有账号登录 = %d %s, want 200 account_created=false", rec.Code, rec.Body.String())
	}
	if got := signupSourceOf(t, fakes, "sub-T1"); got != "invite_link" {
		t.Errorf("已有账号登录后 signup_source = %q, want 不变的 invite_link", got)
	}

	if rec := login("T2", ""); rec.Code != http.StatusOK || !accountCreated(t, rec) {
		t.Errorf("没有声明来源的首次登录 = %d %s", rec.Code, rec.Body.String())
	}
	if got := signupSourceOf(t, fakes, "sub-T2"); got != domain.SignupSourceDirect {
		t.Errorf("没有声明来源 signup_source = %q, want direct", got)
	}
	if rec := login("T3", "invite_typo"); rec.Code != http.StatusOK || !accountCreated(t, rec) {
		t.Errorf("未登记来源的首次登录 = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if got := signupSourceOf(t, fakes, "sub-T3"); got != domain.SignupSourceDirect {
		t.Errorf("未登记来源 signup_source = %q, want direct", got)
	}
	if rec := login("T3", "Bad"); !hasCode(rec, http.StatusBadRequest, "signup_source_invalid") {
		t.Errorf("已有账号带不合法的来源 = %d %s, want 400：格式不随账号是否存在变化", rec.Code, rec.Body.String())
	}
}

// 验证码登录：格式不合法的来源在消费验证码之前拒绝，修正后用同一个码登录并写入来源。
func TestOTPLogin_SignupSourceCheckedBeforeConsumingCode(t *testing.T) {
	s := newOTPServer(t)
	s.svc.AddSignupSources("invite", "invite_link")
	code := s.sendLoginCode(t, otpPhone)
	header := map[string]string{httpserver.HeaderClientPlatform: "web"}
	body := map[string]string{"channel": "sms", "target": otpPhone, "code": code, "signup_source": "invite-link"}
	if rec := s.post(t, http.MethodPost, "/v1/auth/otp/login", body, header); !hasCode(rec, http.StatusBadRequest, "signup_source_invalid") {
		t.Fatalf("来源格式不合法 = %d %s", rec.Code, rec.Body.String())
	}
	body["signup_source"] = "invite_link"
	rec := s.post(t, http.MethodPost, "/v1/auth/otp/login", body, header)
	if rec.Code != http.StatusOK || !accountCreated(t, rec) {
		t.Fatalf("修正后用同一个码 = %d %s, want 200 account_created=true", rec.Code, rec.Body.String())
	}
	if got := signupSourceOf(t, s.fakes, otpPhone); got != "invite_link" {
		t.Errorf("signup_source = %q, want invite_link", got)
	}
}

// 浏览器登录：来源在发起授权时带上，格式不合法时不写 state、不发起授权；兑换时写入新账号，响应带 account_created 和
// return_to；同一身份再登录一次返回 false。
func TestBrowserLogin_SignupSourceFromAuthorize(t *testing.T) {
	e, svc, fakes, _ := newFlowServer(t)
	svc.AddSignupSources("invite", "invite_link")

	rec := doRequest(t, e, httptest.NewRequest(http.MethodGet, "/v1/auth/oauth/wechat-web/authorize?origin="+url.QueryEscape(testWebOrigin)+"&signup_source=Invite", nil))
	if !hasCode(rec, http.StatusBadRequest, "signup_source_invalid") {
		t.Fatalf("authorize 来源格式不合法 = %d %s, want 400", rec.Code, rec.Body.String())
	}
	if fakes.States.Len() != 0 || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("来源格式不合法时不应写 state 或种绑定 cookie：states=%d", fakes.States.Len())
	}

	browserLogin := func(query string) *httptest.ResponseRecorder {
		t.Helper()
		rec := doRequest(t, e, httptest.NewRequest(http.MethodGet, "/v1/auth/oauth/wechat-web/authorize?origin="+url.QueryEscape(testWebOrigin)+"&"+query, nil))
		if rec.Code != http.StatusFound {
			t.Fatalf("authorize = %d %s", rec.Code, rec.Body.String())
		}
		state := strings.TrimPrefix(rec.Header().Get("Location"), "https://open.weixin.qq.com/connect/qrconnect?state=")
		var binding *http.Cookie
		for _, c := range rec.Result().Cookies() {
			if strings.HasPrefix(c.Name, "oauth_b_") {
				binding = c
			}
		}
		req := httptest.NewRequest(http.MethodGet, "/v1/auth/oauth/wechat-web/callback?state="+state+"&code=CODE1", nil)
		req.AddCookie(binding)
		code := locationOf(t, doRequest(t, e, req)).Query().Get("code")
		data, _ := json.Marshal(map[string]string{"code": code})
		req = httptest.NewRequest(http.MethodPost, "/v1/auth/oauth/exchange", strings.NewReader(string(data)))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		req.Header.Set("Origin", testWebOrigin)
		req.AddCookie(binding)
		return doRequest(t, e, req)
	}

	q := url.Values{"return_to": {"/welcome"}, "signup_source": {"invite_link"}}
	rec = browserLogin(q.Encode())
	if rec.Code != http.StatusOK || !accountCreated(t, rec) || !strings.Contains(rec.Body.String(), `"return_to":"/welcome"`) {
		t.Fatalf("首次浏览器登录 = %d %s, want account_created=true 和 return_to", rec.Code, rec.Body.String())
	}
	if got := signupSourceOf(t, fakes, "union-CODE1"); got != "invite_link" {
		t.Errorf("signup_source = %q, want 发起授权时带的 invite_link", got)
	}
	if rec := browserLogin(""); rec.Code != http.StatusOK || accountCreated(t, rec) {
		t.Errorf("同一身份再次浏览器登录 = %d %s, want account_created=false", rec.Code, rec.Body.String())
	}
}
