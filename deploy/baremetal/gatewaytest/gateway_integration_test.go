//go:build integration

// Package gatewaytest 在真实的 OpenResty 里验证网关鉴权（docs/agents/auth.md 的"网关鉴权"）：配置由 render.sh 渲染，
// 渲染出的 <项目>.conf、<项目>_auth.lua 和整机一份的 00-default.conf 原样装进容器；后端是同一个容器里的 stub（真实的
// httpserver 和网关识别器，校验端点按令牌返回约定里的每一种结果）。
package gatewaytest

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"app.local/internal/platform/crypto"
)

const (
	image       = "openresty/openresty:1.27.1.2-alpine"
	domain      = "api.test"
	adminDomain = "adm.test"
	name        = "gw"
	// 同机的第二个项目：不开网关鉴权、只有 HTTP（--no-tls）、不公开文档（生产的渲染方式），和 name 的配置一起装进同一个
	// OpenResty。
	plainName        = "gw2"
	plainDomain      = "api2.test"
	plainAdminDomain = "adm2.test"
	// gatewayDir 是 render.sh --gateway-dir 的默认值：测试按默认值渲染，配置里的绝对路径都在它下面。
	gatewayDir = "/data/apigateway"
	// sessionCookie 是 stub 的前台会话 cookie 名（HTTP_PUBLIC_BASE_URL 是 https）。网关不认识它，只把 Cookie 原样转给校验端点。
	sessionCookie = "__Host-session"
)

type gateway struct {
	t         *testing.T
	ctr       testcontainers.Container
	base      string // 443
	httpBase  string // 80
	noLuaBase string // 8081：转发到同一个后端、但没挂鉴权 Lua 的 location（模拟漏配）
	client    *http.Client
}

// noLuaConf 是测试专用的配置：一个没挂 access_by_lua 的 /v1/ location，模拟"某个 location 漏挂 Lua"的部署错误。
const noLuaConf = `server {
    listen 8081;
    location /v1/ { proxy_pass http://127.0.0.1:8080; }
}
`

func startGateway(t *testing.T) *gateway {
	t.Helper()
	ctx := t.Context()
	root := repoRoot(t)
	dir := t.TempDir()

	stub := filepath.Join(dir, "stub")
	build := exec.Command("go", "build", "-o", stub, "./deploy/baremetal/gatewaytest/stub")
	build.Dir = root
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+runtime.GOARCH)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build stub: %v\n%s", err, out)
	}
	rendered, plain := filepath.Join(dir, "rendered"), filepath.Join(dir, "plain")
	renderConf(t, root, rendered, "--internal-port", "8082", "--admin-port", "8083", "--admin-domain", adminDomain, "--public-docs")
	renderConf(t, root, plain, "--name", plainName, "--api-domain", plainDomain, "--api-port", "8090", "--worker-port", "9091",
		"--admin-port", "8092", "--admin-domain", plainAdminDomain, "--no-tls")
	selfSigned(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "nolua.conf"), []byte(noLuaConf), 0o644); err != nil {
		t.Fatal(err)
	}
	priv, pub, err := crypto.NewAssertionKeyPair()
	if err != nil {
		t.Fatal(err)
	}

	// 挂载目录、由入口脚本放到位：socktainer 下 testcontainers 的 Files 复制不可靠。
	for src, dst := range map[string]string{
		filepath.Join(rendered, "openresty", "00-default.conf"):       "00-default.conf",
		filepath.Join(rendered, "openresty", "lua", name+"_auth.lua"): "auth.lua",
		filepath.Join(rendered, "openresty", name+".conf"):            "project.conf",
		filepath.Join(plain, "openresty", plainName+".conf"):          "plain.conf",
	} {
		copyFile(t, src, filepath.Join(dir, dst))
	}
	install := strings.Join([]string{
		// 镜像的 nginx.conf 只 include /etc/nginx/conf.d/*.conf：那里放一行 include，与服务器上 nginx.conf 的写法相同。
		"echo 'include " + gatewayDir + "/conf.d/*.conf;' > /etc/nginx/conf.d/default.conf",
		"mkdir -p " + strings.Join([]string{gatewayDir + "/conf.d", gatewayDir + "/lua", gatewayDir + "/logs",
			gatewayDir + "/ssl/" + domain, gatewayDir + "/ssl/" + adminDomain}, " "),
		"cp /gw/00-default.conf " + gatewayDir + "/conf.d/00-default.conf",
		"cp /gw/project.conf " + gatewayDir + "/conf.d/" + name + ".conf",
		"cp /gw/auth.lua " + gatewayDir + "/lua/" + name + "_auth.lua",
		"cp /gw/nolua.conf " + gatewayDir + "/conf.d/zz-nolua.conf",
		"cp /gw/tls.crt " + gatewayDir + "/ssl/" + domain + "/" + domain + ".pem",
		"cp /gw/tls.key " + gatewayDir + "/ssl/" + domain + "/" + domain + ".key",
		"cp /gw/tls.crt " + gatewayDir + "/ssl/" + adminDomain + "/" + adminDomain + ".pem",
		"cp /gw/tls.key " + gatewayDir + "/ssl/" + adminDomain + "/" + adminDomain + ".key",
		"cp /gw/plain.conf " + gatewayDir + "/conf.d/" + plainName + ".conf",
		"(/gw/stub &)",
		"exec openresty -g 'daemon off;'",
	}, " && ")
	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        image,
			ExposedPorts: []string{"443/tcp", "80/tcp", "8081/tcp"},
			HostConfigModifier: func(hc *container.HostConfig) {
				hc.Binds = append(hc.Binds, dir+":/gw:ro")
			},
			Env:        map[string]string{"STUB_SIGNING_KEY": priv, "STUB_PUBLIC_KEY": pub},
			Entrypoint: []string{"sh", "-c", install},
			WaitingFor: wait.ForAll(wait.ForLog("stub ready"), wait.ForListeningPort("443/tcp"), wait.ForListeningPort("80/tcp"),
				wait.ForListeningPort("8081/tcp")).
				WithDeadline(time.Minute),
		},
		Started: true,
	})
	if ctr != nil {
		t.Cleanup(func() { _ = ctr.Terminate(context.Background()) })
	}
	if err != nil {
		if ctr != nil {
			if logs, lerr := ctr.Logs(context.Background()); lerr == nil {
				out, _ := io.ReadAll(logs)
				t.Logf("container logs:\n%s", out)
			}
		}
		t.Fatalf("start openresty: %v", err)
	}
	host, err := ctr.Host(ctx)
	if err != nil {
		t.Fatal(err)
	}
	port, err := ctr.MappedPort(ctx, "443/tcp")
	if err != nil {
		t.Fatal(err)
	}
	httpPort, err := ctr.MappedPort(ctx, "80/tcp")
	if err != nil {
		t.Fatal(err)
	}
	noLuaPort, err := ctr.MappedPort(ctx, "8081/tcp")
	if err != nil {
		t.Fatal(err)
	}
	return &gateway{
		t:         t,
		ctr:       ctr,
		base:      "https://" + net.JoinHostPort(host, port.Port()),
		httpBase:  "http://" + net.JoinHostPort(host, httpPort.Port()),
		noLuaBase: "http://" + net.JoinHostPort(host, noLuaPort.Port()),
		client: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
			TLSClientConfig: &tls.Config{ServerName: domain, InsecureSkipVerify: true},
		}},
	}
}

func (g *gateway) do(method, path string, header map[string]string, body io.Reader) (*http.Response, []byte) {
	g.t.Helper()
	return g.doAt(g.base, method, path, header, body)
}

func (g *gateway) doAt(base, method, path string, header map[string]string, body io.Reader) (*http.Response, []byte) {
	g.t.Helper()
	h := http.Header{}
	for k, v := range header {
		h.Set(k, v)
	}
	return g.doHeader(base, method, path, h, body)
}

// doHeader 用于同名请求头不止一个的请求（如多个 Cookie 头）。
func (g *gateway) doHeader(base, method, path string, header http.Header, body io.Reader) (*http.Response, []byte) {
	g.t.Helper()
	req, err := http.NewRequestWithContext(g.t.Context(), method, base+path, body)
	if err != nil {
		g.t.Fatal(err)
	}
	req.Host = domain
	req.Header = header
	resp, err := g.client.Do(req)
	if err != nil {
		g.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

type verifyCall struct {
	Header http.Header `json:"header"`
	At     time.Time   `json:"at"`
}

func (g *gateway) verifyCalls() []verifyCall {
	g.t.Helper()
	_, body := g.do(http.MethodGet, "/v1/debug/verify-calls", nil, nil)
	var calls []verifyCall
	if err := json.Unmarshal(body, &calls); err != nil {
		g.t.Fatalf("verify-calls: %v %s", err, body)
	}
	return calls
}

func (g *gateway) accessLog() string {
	g.t.Helper()
	_, r, err := g.ctr.Exec(g.t.Context(), []string{"cat", gatewayDir + "/logs/" + name + "_access.log"})
	if err != nil {
		g.t.Fatal(err)
	}
	data, _ := io.ReadAll(r)
	return string(data)
}

// clearsSessionCookie 报告响应是否带了清除会话 cookie 的 Set-Cookie。
func clearsSessionCookie(resp *http.Response) bool {
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookie && c.Value == "" && c.MaxAge < 0 {
			return true
		}
	}
	return false
}

func hasCode(resp *http.Response, body []byte, status int, code string) bool {
	return resp.StatusCode == status && bytes.Contains(body, []byte(`"code":"`+code+`"`))
}

func TestGateway(t *testing.T) {
	g := startGateway(t)

	t.Run("匿名请求不发子请求，客户端自带的身份头被清掉", func(t *testing.T) {
		before := len(g.verifyCalls())
		resp, body := g.do(http.MethodGet, "/v1/public", map[string]string{
			"X-Auth-Assertion": "forged", "X-Auth-Status": "session_replaced",
		}, nil)
		var seen map[string]string
		_ = json.Unmarshal(body, &seen)
		if resp.StatusCode != http.StatusOK || seen["assertion"] != "" || seen["status"] != "" {
			t.Errorf("= %d %s, want 200 且后端看不到客户端带来的 X-Auth-*", resp.StatusCode, body)
		}
		if after := len(g.verifyCalls()); after != before {
			t.Errorf("匿名请求发了 %d 次子请求", after-before)
		}
	})

	t.Run("有效令牌：后端拿到断言里的身份，校验和业务同一个 trace_id", func(t *testing.T) {
		resp, body := g.do(http.MethodGet, "/v1/whoami", map[string]string{
			"Authorization": "Bearer valid", "Cookie": "theme=dark", "Origin": "https://app.test", "X-Client-Platform": "ios",
		}, nil)
		if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"user_id":"u-1"`)) {
			t.Fatalf("= %d %s", resp.StatusCode, body)
		}
		calls := g.verifyCalls()
		last := calls[len(calls)-1].Header
		for _, h := range []string{"Origin", "X-Client-Platform"} {
			if last.Get(h) != "" {
				t.Errorf("子请求不应转发 %s：%v", h, last)
			}
		}
		if last.Get("Authorization") != "Bearer valid" || last.Get("Cookie") != "theme=dark" || last.Get("Content-Length") != "" {
			t.Errorf("子请求的请求头 = %v", last)
		}
		traceID := resp.Header.Get("X-Trace-Id")
		if traceID == "" || last.Get("X-Trace-Id") != traceID {
			t.Errorf("子请求 X-Trace-Id = %q，业务请求 = %q，want 相同", last.Get("X-Trace-Id"), traceID)
		}
		if !strings.Contains(g.accessLog(), `"auth":"ok"`) {
			t.Errorf("访问日志应记 auth=ok：%s", g.accessLog())
		}
	})

	t.Run("失效原因原样转给后端：401 invalid_token、session_replaced", func(t *testing.T) {
		for token, code := range map[string]string{"invalid": "invalid_token", "replaced": "session_replaced"} {
			resp, body := g.do(http.MethodGet, "/v1/whoami", map[string]string{"Authorization": "Bearer " + token}, nil)
			if !hasCode(resp, body, http.StatusUnauthorized, code) {
				t.Errorf("%s = %d %s, want 401 %s", token, resp.StatusCode, body, code)
			}
		}
		// 公开接口带失效令牌照常处理。
		if resp, body := g.do(http.MethodGet, "/v1/public", map[string]string{"Authorization": "Bearer invalid"}, nil); resp.StatusCode != http.StatusOK {
			t.Errorf("公开接口带失效令牌 = %d %s", resp.StatusCode, body)
		}
	})

	t.Run("登录可选：没带令牌匿名，有效令牌有身份，失效令牌 401（不降级成匿名）", func(t *testing.T) {
		if resp, body := g.do(http.MethodGet, "/v1/optional", nil, nil); resp.StatusCode != http.StatusOK ||
			!bytes.Contains(body, []byte(`"anonymous":true`)) {
			t.Errorf("没带令牌 = %d %s, want 匿名", resp.StatusCode, body)
		}
		if resp, body := g.do(http.MethodGet, "/v1/optional", map[string]string{"Authorization": "Bearer valid"}, nil); resp.StatusCode != http.StatusOK ||
			!bytes.Contains(body, []byte(`"user_id":"u-1"`)) {
			t.Errorf("有效令牌 = %d %s, want u-1", resp.StatusCode, body)
		}
		for token, code := range map[string]string{"invalid": "invalid_token", "replaced": "session_replaced"} {
			if resp, body := g.do(http.MethodGet, "/v1/optional", map[string]string{"Authorization": "Bearer " + token}, nil); !hasCode(resp, body, http.StatusUnauthorized, code) {
				t.Errorf("%s = %d %s, want 401 %s", token, resp.StatusCode, body, code)
			}
		}
		if resp, body := g.do(http.MethodGet, "/v1/whoami", nil, nil); !hasCode(resp, body, http.StatusUnauthorized, "authentication_required") {
			t.Errorf("必须登录的操作没带令牌 = %d %s, want 401 authentication_required", resp.StatusCode, body)
		}
	})

	t.Run("网关把 Authorization 原样转给后端：后端以它判断有没有带令牌", func(t *testing.T) {
		resp, body := g.do(http.MethodGet, "/v1/echo-authorization", map[string]string{"Authorization": "Bearer valid"}, nil)
		if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"authorization":"Bearer valid"`)) {
			t.Errorf("= %d %s, want 后端收到 Authorization: Bearer valid", resp.StatusCode, body)
		}
	})

	t.Run("只带会话 cookie：Cookie 原样转给校验端点，后端拿到断言、收不到 Authorization", func(t *testing.T) {
		before := len(g.verifyCalls())
		cookie := "theme=dark; " + sessionCookie + "=valid"
		resp, body := g.do(http.MethodGet, "/v1/whoami", map[string]string{"Cookie": cookie}, nil)
		if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"user_id":"u-1"`)) {
			t.Fatalf("= %d %s, want 200 u-1", resp.StatusCode, body)
		}
		calls := g.verifyCalls()[before:]
		if len(calls) != 1 {
			t.Fatalf("子请求 %d 次，want 1", len(calls))
		}
		if h := calls[0].Header; h.Get("Cookie") != cookie || h.Get("Authorization") != "" {
			t.Errorf("子请求的请求头 = %v，want 原样的 Cookie、没有 Authorization", h)
		}
		resp, body = g.do(http.MethodGet, "/v1/echo-authorization", map[string]string{"Cookie": sessionCookie + "=valid"}, nil)
		if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"authorization":""`)) {
			t.Errorf("= %d %s, want 后端收不到 Authorization（网关不改主请求的请求头）", resp.StatusCode, body)
		}
	})

	// 校验端点和后端看到的请求头要一致，两边才会对凭据做出同样的判断：nginx 把多个 Cookie 头合成一个转给校验端点，
	// 多个 Authorization 头直接 400。
	t.Run("同名请求头不止一个：校验端点和后端的判断一致", func(t *testing.T) {
		valid := func(name string, h http.Header) {
			t.Helper()
			resp, body := g.doHeader(g.base, http.MethodGet, "/v1/whoami", h, nil)
			if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"user_id":"u-1"`)) {
				t.Errorf("%s = %d %s, want 200 u-1", name, resp.StatusCode, body)
			}
		}
		valid("多个 Cookie 头", http.Header{"Cookie": {"theme=dark", sessionCookie + "=valid"}})
		valid("Authorization 优先于 cookie", http.Header{"Authorization": {"Bearer valid"}, "Cookie": {sessionCookie + "=invalid"}})

		resp, body := g.doHeader(g.base, http.MethodGet, "/v1/whoami",
			http.Header{"Cookie": {sessionCookie + "=valid", sessionCookie + "=other"}}, nil)
		if !hasCode(resp, body, http.StatusUnauthorized, "invalid_token") || !clearsSessionCookie(resp) {
			t.Errorf("会话 cookie 分在两个头里 = %d %s, want 401 invalid_token 并清除 cookie", resp.StatusCode, body)
		}
		before := len(g.verifyCalls())
		resp, body = g.doHeader(g.base, http.MethodGet, "/v1/whoami", http.Header{"Authorization": {"Bearer valid", "Bearer valid"}}, nil)
		if resp.StatusCode != http.StatusBadRequest || len(g.verifyCalls()) != before {
			t.Errorf("多个 Authorization 头 = %d %s, want nginx 直接 400、不发子请求", resp.StatusCode, body)
		}
	})

	t.Run("只带别的 cookie：不发子请求，匿名；名字里有 session 的别的 cookie 由校验端点判匿名", func(t *testing.T) {
		for cookie, calls := range map[string]int{"theme=dark; acw_tc=x": 0, "admin_session=x": 1} {
			before := len(g.verifyCalls())
			resp, body := g.do(http.MethodGet, "/v1/optional", map[string]string{"Cookie": cookie}, nil)
			if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"anonymous":true`)) {
				t.Errorf("%s = %d %s, want 匿名", cookie, resp.StatusCode, body)
			}
			if got := len(g.verifyCalls()) - before; got != calls {
				t.Errorf("%s 发了 %d 次子请求，want %d", cookie, got, calls)
			}
		}
	})

	t.Run("cookie 凭据的写请求：Origin 不在名单里经网关后被后端 403 cross_site_request", func(t *testing.T) {
		for name, origin := range map[string]string{"别的站点": "https://evil.test", "不带 Origin": ""} {
			h := map[string]string{"Cookie": sessionCookie + "=valid"}
			if origin != "" {
				h["Origin"] = origin
			}
			if resp, body := g.do(http.MethodPost, "/v1/write", h, nil); !hasCode(resp, body, http.StatusForbidden, "cross_site_request") {
				t.Errorf("%s = %d %s, want 403 cross_site_request", name, resp.StatusCode, body)
			}
		}
		resp, body := g.do(http.MethodPost, "/v1/write", map[string]string{"Cookie": sessionCookie + "=valid", "Origin": "https://app.test"}, nil)
		if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"user_id":"u-1"`)) {
			t.Errorf("名单里的 Origin = %d %s, want 200 u-1", resp.StatusCode, body)
		}
		// Authorization 凭据不受 Origin 限制。
		resp, body = g.do(http.MethodPost, "/v1/write", map[string]string{"Authorization": "Bearer valid", "Origin": "https://evil.test"}, nil)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("Authorization 凭据 = %d %s, want 200", resp.StatusCode, body)
		}
	})

	t.Run("cookie 失效：后端 401 并清除 cookie；Authorization 失效不下发 Set-Cookie", func(t *testing.T) {
		for token, code := range map[string]string{"invalid": "invalid_token", "replaced": "session_replaced"} {
			resp, body := g.do(http.MethodGet, "/v1/whoami", map[string]string{"Cookie": sessionCookie + "=" + token}, nil)
			if !hasCode(resp, body, http.StatusUnauthorized, code) || !clearsSessionCookie(resp) {
				t.Errorf("cookie %s = %d %v %s, want 401 %s 并清除 cookie", token, resp.StatusCode, resp.Header, body, code)
			}
			resp, body = g.do(http.MethodGet, "/v1/whoami", map[string]string{"Authorization": "Bearer " + token}, nil)
			if !hasCode(resp, body, http.StatusUnauthorized, code) || resp.Header.Get("Set-Cookie") != "" {
				t.Errorf("Authorization %s = %d %v %s, want 401 %s 且没有 Set-Cookie", token, resp.StatusCode, resp.Header, body, code)
			}
		}
	})

	t.Run("漏挂 Lua 的 location：带令牌 503（不是 401，不把用户登出），不带令牌照常匿名", func(t *testing.T) {
		for _, path := range []string{"/v1/whoami", "/v1/optional"} {
			for _, h := range []map[string]string{{"Authorization": "Bearer valid"}, {"Cookie": sessionCookie + "=valid"}} {
				resp, body := g.doAt(g.noLuaBase, http.MethodGet, path, h, nil)
				if !hasCode(resp, body, http.StatusServiceUnavailable, "auth_unavailable") {
					t.Errorf("%s 带令牌 %v = %d %s, want 503 auth_unavailable", path, h, resp.StatusCode, body)
				}
			}
		}
		if resp, body := g.doAt(g.noLuaBase, http.MethodGet, "/v1/optional", nil, nil); resp.StatusCode != http.StatusOK ||
			!bytes.Contains(body, []byte(`"anonymous":true`)) {
			t.Errorf("不带令牌 = %d %s, want 匿名", resp.StatusCode, body)
		}
	})

	t.Run("校验不可用：503 auth_unavailable，不是 401", func(t *testing.T) {
		for _, token := range []string{"error", "down"} {
			resp, body := g.do(http.MethodGet, "/v1/whoami", map[string]string{"Authorization": "Bearer " + token}, nil)
			if !hasCode(resp, body, http.StatusServiceUnavailable, "auth_unavailable") || resp.Header.Get("X-Trace-Id") == "" {
				t.Errorf("%s = %d %v %s, want 503 auth_unavailable + X-Trace-Id", token, resp.StatusCode, resp.Header, body)
			}
		}
		if !strings.Contains(g.accessLog(), `"auth":"unavailable"`) {
			t.Error("访问日志应记 auth=unavailable")
		}
	})

	t.Run("校验端点限流：429 原样回给客户端", func(t *testing.T) {
		resp, body := g.do(http.MethodGet, "/v1/whoami", map[string]string{"Authorization": "Bearer limited"}, nil)
		if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "1" ||
			!bytes.Contains(body, []byte("rate limit exceeded")) {
			t.Errorf("= %d %v %s, want 429 + Retry-After + 校验端点的响应体", resp.StatusCode, resp.Header, body)
		}
	})

	t.Run("不认识的域名不落到任何项目：HTTPS 拒绝握手，HTTP 直接断开", func(t *testing.T) {
		u, _ := url.Parse(g.base)
		conn, err := tls.Dial("tcp", u.Host, &tls.Config{ServerName: "unknown.test", InsecureSkipVerify: true})
		if err == nil {
			_ = conn.Close()
			t.Error("不认识的 SNI 握手成功了，应该被 00-default.conf 拒绝")
		}

		noRedirect := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
		get := func(host string) (*http.Response, error) {
			req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, g.httpBase+"/v1/x", nil)
			req.Host = host
			return noRedirect.Do(req)
		}
		if resp, err := get("unknown.test"); err == nil {
			_ = resp.Body.Close()
			t.Errorf("不认识的 Host 得到了响应 %d，应该被直接断开", resp.StatusCode)
		}
		resp, err := get(domain)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusMovedPermanently || resp.Header.Get("Location") != "https://"+domain+"/v1/x" {
			t.Errorf("项目的域名 = %d %s，want 301 跳转 https", resp.StatusCode, resp.Header.Get("Location"))
		}
	})

	t.Run("文档：--public-docs 时网关转发前台和后台的文档，不带时（生产）前台、后台都拦掉", func(t *testing.T) {
		// 后端（stub）的前台 server 开了文档，后台桩对任何路径都返回 200：404 只可能来自网关。
		for _, path := range []string{"/docs", "/openapi.yaml"} {
			if resp, body := g.do(http.MethodGet, path, nil, nil); resp.StatusCode != http.StatusOK {
				t.Errorf("--public-docs 前台 %s = %d %.80s, want 200", path, resp.StatusCode, body)
			}
			if resp := g.plain(t, plainDomain, path); resp.StatusCode != http.StatusNotFound {
				t.Errorf("生产前台 %s = %d, want 网关 404", path, resp.StatusCode)
			}
		}
		for _, path := range []string{"/docs", "/admin.yaml"} {
			if resp := g.adminTLS(t, path); resp.StatusCode != http.StatusOK {
				t.Errorf("--public-docs 后台 %s = %d, want 200", path, resp.StatusCode)
			}
			if resp := g.plain(t, plainAdminDomain, path); resp.StatusCode != http.StatusNotFound {
				t.Errorf("生产后台 %s = %d, want 网关 404", path, resp.StatusCode)
			}
		}
		if resp := g.plain(t, plainAdminDomain, "/admin/v1/x"); resp.StatusCode != http.StatusOK {
			t.Errorf("生产后台的其它路径 = %d, want 200（转给后台）", resp.StatusCode)
		}
	})

	t.Run("带请求体的请求：先读完请求体再换断言，请求体完整到达后端", func(t *testing.T) {
		const size = 1 << 20
		pr, pw := io.Pipe()
		sent := make(chan time.Time, 1)
		go func() {
			_, _ = pw.Write(make([]byte, size/2))
			time.Sleep(2 * time.Second)
			_, _ = pw.Write(make([]byte, size/2))
			sent <- time.Now()
			_ = pw.Close()
		}()
		// 子请求的时间由容器里的 stub 记录，容器时钟和宿主机可能差一两秒：先发一个带令牌的请求，用它在 stub 里的时间作参照，
		// 只在容器时钟上比较。请求体中间停了 2 秒，网关要是不等请求体读完就换断言，两次子请求只差几毫秒。
		before := len(g.verifyCalls())
		g.do(http.MethodGet, "/v1/x", map[string]string{"Authorization": "Bearer valid"}, nil)
		marks := g.verifyCalls()[before:]
		if len(marks) != 1 {
			t.Fatalf("参照请求的子请求 = %v，want 1 次", marks)
		}
		ref := marks[0].At
		start := len(g.verifyCalls())
		resp, body := g.do(http.MethodPost, "/v1/upload", map[string]string{"Authorization": "Bearer valid", "Content-Type": "application/octet-stream"}, pr)
		if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"bytes":1048576`)) {
			t.Fatalf("= %d %s", resp.StatusCode, body)
		}
		<-sent
		calls := g.verifyCalls()[start:]
		if len(calls) != 1 || calls[0].At.Sub(ref) < 1500*time.Millisecond {
			t.Errorf("子请求 %v 只比参照 %v 晚 %v：断言要在请求体读完之后才签发（请求体中间停了 2 秒）", calls, ref, func() time.Duration {
				if len(calls) == 0 {
					return 0
				}
				return calls[0].At.Sub(ref)
			}())
		}
	})
}

// plain 经 80 端口请求第二个项目（--no-tls）的 host。
func (g *gateway) plain(t *testing.T, host, path string) *http.Response {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, g.httpBase+path, nil)
	req.Host = host
	resp, err := g.client.Do(req)
	if err != nil {
		t.Fatalf("%s%s: %v", host, path, err)
	}
	_ = resp.Body.Close()
	return resp
}

// adminTLS 经 443 端口请求第一个项目的后台域名。
func (g *gateway) adminTLS(t *testing.T, path string) *http.Response {
	t.Helper()
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{ServerName: adminDomain, InsecureSkipVerify: true},
	}}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, g.base+path, nil)
	req.Host = adminDomain
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s%s: %v", adminDomain, path, err)
	}
	_ = resp.Body.Close()
	return resp
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "..", "..", "..")
}

// selfSigned 在 dir 下写 tls.crt、tls.key（api.test、adm.test 的自签证书）。
func selfSigned(t *testing.T, dir string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: domain}, DNSNames: []string{domain, adminDomain},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	crtPath, keyPath := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	if err := os.WriteFile(crtPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// renderConf 用 render.sh 渲染一份配置到 out（项目名、端口、域名与容器里的布局一致），extra 是额外参数。
func renderConf(t *testing.T, root, out string, extra ...string) {
	t.Helper()
	args := append([]string{"--name", name, "--api-port", "8080", "--worker-port", "9090", "--api-domain", domain, "--out", out}, extra...)
	cmd := exec.Command("deploy/baremetal/render.sh", args...)
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("render.sh: %v\n%s", err, output)
	}
}
