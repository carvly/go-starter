// Command stub 是网关鉴权集成测试（deploy/baremetal/gatewaytest）放进 OpenResty 容器里的后端：
//
//   - 内部端口（:8082）：会话校验端点的桩，凭据按真实的 httpserver.ParseCredential 取（Authorization 或会话 cookie），按令牌
//     返回约定里的每一种结果（Go 端真实的校验端点另有单元测试）；
//   - 前台端口（:8080）：真实的 httpserver（网关后部署：信任 X-Trace-Id）、真实的 NewGatewayIdentifier 和 NewRequireUser。
//     HTTP_PUBLIC_BASE_URL 是 https，会话 cookie 名是 __Host-session；Web 前端的 origin 是 https://app.test（cookie 凭据的
//     写请求只接受它）。开了 API 文档：经网关能不能访问由网关配置（render.sh --public-docs）决定；
//   - 后台端口（:8083、:8092）和第二个项目的前台端口（:8090）：见 main 里的说明。
//
// 它验证的是 OpenResty 配置和 gateway_auth.lua 与 Go 端之间的约定，不是会话逻辑本身。
package main

import (
	"io"
	"log"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v5"

	"app.local/internal/config"
	"app.local/internal/platform/apispec"
	"app.local/internal/platform/crypto"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/tracing"
)

// verifyCall 是校验端点收到的一次请求，经 /v1/debug/verify-calls 给测试看。
type verifyCall struct {
	Header http.Header `json:"header"`
	At     time.Time   `json:"at"`
}

func main() {
	signer, err := crypto.NewAssertionSigner(os.Getenv("STUB_SIGNING_KEY"), "k1")
	if err != nil {
		log.Fatal(err)
	}
	verifier, err := crypto.NewAssertionVerifier(map[string]string{"k1": os.Getenv("STUB_PUBLIC_KEY")})
	if err != nil {
		log.Fatal(err)
	}
	var (
		mu    sync.Mutex
		calls []verifyCall
	)
	httpCfg := config.HTTPConfig{
		BodyLimitBytes: 4 << 20, RequestTimeout: 60 * time.Second, GlobalRateLimitPerSecond: 1000, TrustedProxy: true,
		PublicBaseURL: "https://api.test", SessionCookieOrigins: []string{"https://app.test"}, APIDocsEnabled: true,
	}
	sessionCookie := httpserver.SessionCookieFrom(httpCfg)

	internal := http.NewServeMux()
	internal.HandleFunc("GET /internal/auth/verify", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, verifyCall{Header: r.Header.Clone(), At: time.Now()})
		mu.Unlock()
		cred, err := httpserver.ParseCredential(r, sessionCookie)
		token := cred.Value
		if cred.Source == httpserver.CredentialHeader {
			token = strings.TrimPrefix(token, "Bearer ")
		}
		switch {
		case err == nil && cred.Source == httpserver.CredentialNone:
			w.Header().Set(httpserver.HeaderAuthStatus, "anonymous")
		case err != nil:
			w.Header().Set(httpserver.HeaderAuthStatus, "invalid_token")
		case token == "valid":
			assertion, err := signer.Sign(crypto.Assertion{UserID: "u-1", SessionID: "s-1", AuthTime: time.Now(), ReauthUntil: time.Now().Add(time.Minute)})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set(httpserver.HeaderAuthAssertion, assertion)
		case token == "replaced":
			w.Header().Set(httpserver.HeaderAuthStatus, "session_replaced")
		case token == "limited":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"code":"http_error","message":"rate limit exceeded"}`))
			return
		case token == "error":
			http.Error(w, "db down", http.StatusInternalServerError)
			return
		case token == "down":
			// 模拟 user 服务连接中断：nginx 拿到 502，网关应返回 503。
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
		default:
			w.Header().Set(httpserver.HeaderAuthStatus, "invalid_token")
		}
		w.WriteHeader(http.StatusOK)
	})

	auth := httpserver.NewRequireUser()
	// 前台 server 要求每条业务路由都有访问声明；桩的路由都没有门槛。
	ops, err := apispec.ParseAPIOperations([]byte(`
tags: [{name: stub}]
paths:
  /whoami: {get: {tags: [stub]}}
  /upload: {post: {tags: [stub]}}
  /write: {post: {tags: [stub]}}
  /optional: {get: {tags: [stub]}}
  /echo-authorization: {get: {tags: [stub]}}
  /public: {get: {tags: [stub]}}
  /debug/verify-calls: {get: {tags: [stub]}}
`))
	if err != nil {
		log.Fatal(err)
	}
	front, err := httpserver.New(httpserver.Deps{
		Operations:      ops,
		Logger:          slog.New(slog.NewJSONHandler(os.Stderr, nil)),
		HTTP:            httpCfg,
		CORS:            config.CORSConfig{AllowOrigins: []string{"https://app.test"}},
		Tracer:          tracing.Disabled(),
		UserIdentifiers: []httpserver.UserIdentifier{httpserver.NewGatewayIdentifier(verifier)},
		Routes: []func(*echo.Group){func(g *echo.Group) {
			g.GET("/whoami", func(c *echo.Context) error {
				s, _ := httpserver.UserSessionFrom(c)
				return c.JSON(http.StatusOK, map[string]any{"user_id": s.UserID, "session_id": s.SessionID})
			}, auth)
			g.POST("/upload", func(c *echo.Context) error {
				n, err := io.Copy(io.Discard, c.Request().Body)
				if err != nil {
					return err
				}
				return c.JSON(http.StatusOK, map[string]any{"bytes": n})
			}, auth)
			// 读身份的写请求：cookie 凭据要过后端的 CSRF 检查。
			g.POST("/write", func(c *echo.Context) error {
				s, _ := httpserver.UserSessionFrom(c)
				return c.JSON(http.StatusOK, map[string]any{"user_id": s.UserID})
			}, auth)
			// 登录可选：没带令牌匿名，带了令牌按网关的结果识别，识别失败原样返回。
			g.GET("/optional", func(c *echo.Context) error {
				s, ok, err := httpserver.OptionalUserSessionFrom(c)
				if err != nil {
					return err
				}
				return c.JSON(http.StatusOK, map[string]any{"anonymous": !ok, "user_id": s.UserID})
			})
			// 回显后端收到的 Authorization：网关必须原样转发它，后端以它判断有没有带令牌。
			g.GET("/echo-authorization", func(c *echo.Context) error {
				return c.JSON(http.StatusOK, map[string]any{"authorization": c.Request().Header.Get(echo.HeaderAuthorization)})
			})
			g.GET("/public", func(c *echo.Context) error {
				return c.JSON(http.StatusOK, map[string]any{
					"assertion": c.Request().Header.Get(httpserver.HeaderAuthAssertion),
					"status":    c.Request().Header.Get(httpserver.HeaderAuthStatus),
				})
			})
			g.GET("/debug/verify-calls", func(c *echo.Context) error {
				mu.Lock()
				defer mu.Unlock()
				return c.JSON(http.StatusOK, calls)
			})
		}},
	})
	if err != nil {
		log.Fatal(err)
	}
	go func() { log.Fatal(http.ListenAndServe(":8082", internal)) }()
	// 后台的桩（两个项目的后台端口）：任何路径都返回 200，网关拦掉的路径才是 404。
	admin := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	go func() { log.Fatal(http.ListenAndServe(":8083", admin)) }()
	go func() { log.Fatal(http.ListenAndServe(":8092", admin)) }()
	// 第二个项目的前台：同一个 server，开了文档，网关不转发时才是 404。
	go func() { log.Fatal(http.ListenAndServe(":8090", front)) }()
	log.Println("stub ready")
	log.Fatal(http.ListenAndServe(":8080", front))
}
