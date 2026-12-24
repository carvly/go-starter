package httpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"app.local/internal/config"
	"app.local/internal/kit/errs"
	"app.local/internal/platform/apispec"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/tracing"
)

var (
	errWidgetNotFound = errs.New(errs.KindNotFound, "widget_not_found", "widget not found")
	errWidgetBusy     = errs.New(errs.KindTooManyRequests, "widget_busy", "try again later")
)

func discardLogger() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

func testRoutes(g *echo.Group) {
	g.POST("/widgets", func(c *echo.Context) error {
		var v struct{}
		return c.Bind(&v)
	})
	g.GET("/widgets/:id", func(c *echo.Context) error {
		return c.NoContent(http.StatusNoContent)
	})
	g.GET("/widgets/missing", func(*echo.Context) error {
		return fmt.Errorf("get widget: %w", fmt.Errorf("repo: %w", errWidgetNotFound))
	})
	g.GET("/widgets/busy", func(*echo.Context) error {
		return fmt.Errorf("busy: %w", errWidgetBusy.WithRetryAfter(89500*time.Millisecond))
	})
	g.GET("/widgets/broken", func(*echo.Context) error {
		return errors.New(`pq: relation "widgets" does not exist at /srv/app/internal/x.go:42`)
	})
	g.GET("/widgets/panic", func(*echo.Context) error {
		panic("boom: secret at /srv/app/internal/x.go:42")
	})
	g.POST("/notes", func(c *echo.Context) error {
		var req noteRequest
		if err := c.Bind(&req); err != nil {
			return err
		}
		return c.NoContent(http.StatusNoContent)
	})
	g.GET("/notes/:id", func(c *echo.Context) error {
		return c.String(http.StatusOK, c.Param("id")+c.QueryParam("q"))
	})
	g.POST("/widgets", func(c *echo.Context) error {
		var req widgetRequest
		if err := c.Bind(&req); err != nil {
			return err
		}
		if err := c.Validate(&req); err != nil {
			return err
		}
		return c.NoContent(http.StatusNoContent)
	})
}

type widgetRequest struct {
	ProductID string `json:"product_id" validate:"required,uuid"`
	Quantity  int64  `json:"quantity" validate:"gt=0"`
}

type noteRequest struct {
	Title *string           `json:"title"`
	Tags  []string          `json:"tags"`
	Meta  map[string]string `json:"meta"`
	Items []struct {
		Text string `json:"text"`
	} `json:"items"`
	Extra any `json:"extra"`
}

func newTestServer(t *testing.T, logger *slog.Logger, apiDocs bool, pingers ...httpserver.Pinger) *echo.Echo {
	t.Helper()
	e, err := httpserver.New(declared(httpserver.Deps{
		Tracer: tracing.Disabled(),
		Logger: logger,
		HTTP: config.HTTPConfig{
			BodyLimitBytes:           2 * 1024 * 1024,
			RequestTimeout:           5 * time.Second,
			GlobalRateLimitPerSecond: 1000,
			APIDocsEnabled:           apiDocs,
		},
		CORS:    config.CORSConfig{AllowOrigins: []string{"https://example.com"}},
		Pingers: pingers,
		Routes:  []func(*echo.Group){testRoutes},
	}))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return e
}

func get(e *echo.Echo, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func decodeError(t *testing.T, rec *httptest.ResponseRecorder) httpserver.ErrorBody {
	t.Helper()
	var body httpserver.ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	return body
}

type pingerFunc func(context.Context) error

func (f pingerFunc) Ping(ctx context.Context) error { return f(ctx) }

func TestServer_HealthEndpoints(t *testing.T) {
	e := newTestServer(t, discardLogger(), false)
	if rec := get(e, "/healthz"); rec.Code != http.StatusOK {
		t.Errorf("/healthz status = %d, want 200", rec.Code)
	}
	if rec := get(e, "/readyz"); rec.Code != http.StatusOK {
		t.Errorf("/readyz status = %d, want 200（没有依赖时直接就绪）", rec.Code)
	}

	down := newTestServer(t, discardLogger(), false, pingerFunc(func(context.Context) error { return errors.New("down") }))
	if rec := get(down, "/readyz"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("依赖不可用时 /readyz status = %d, want 503", rec.Code)
	}
}

// 业务错误只返回 Code/Message，不能带 %w 包装出来的调用链前缀。
func TestServer_BusinessError_RendersCodeAndMessageOnly(t *testing.T) {
	e := newTestServer(t, discardLogger(), false)

	rec := get(e, "/v1/widgets/missing")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	body := decodeError(t, rec)
	if body.Code != "widget_not_found" || body.Message != "widget not found" {
		t.Errorf("body = %+v, want code=widget_not_found message=%q", body, "widget not found")
	}
}

// Bind 遇到不认识的 Content-Type 返回不带 message 的 415：响应用状态码的标准文案，不是 500 的文案。
func TestServer_UnsupportedMediaTypeHasStatusText(t *testing.T) {
	e := newTestServer(t, discardLogger(), false)
	req := httptest.NewRequest(http.MethodPost, "/v1/widgets", strings.NewReader("{bad"))
	req.Header.Set(echo.HeaderContentType, "text/plain")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if body := decodeError(t, rec); rec.Code != http.StatusUnsupportedMediaType || body.Message != "Unsupported Media Type" {
		t.Errorf("status = %d, body = %+v, want 415 Unsupported Media Type", rec.Code, body)
	}
}

// 需要等待的错误返回 429，剩余秒数（向上取整）同时写进 Retry-After 响应头和响应体。
func TestServer_TooManyRequestsCarriesRetryAfter(t *testing.T) {
	e := newTestServer(t, discardLogger(), false)

	rec := get(e, "/v1/widgets/busy")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "90" {
		t.Errorf("Retry-After = %q, want 90", got)
	}
	if body := decodeError(t, rec); body.Code != "widget_busy" || body.RetryAfter != 90 {
		t.Errorf("body = %+v, want code=widget_busy retry_after=90", body)
	}
	if strings.Contains(get(e, "/v1/widgets/missing").Body.String(), "retry_after") {
		t.Error("不需要等待的错误不带 retry_after")
	}
}

func TestServer_UnknownErrorDoesNotLeakDetails(t *testing.T) {
	e := newTestServer(t, discardLogger(), false)

	rec := get(e, "/v1/widgets/broken")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	body := decodeError(t, rec)
	if body.Code != "internal_error" || strings.Contains(rec.Body.String(), "pq:") || strings.Contains(rec.Body.String(), ".go:") {
		t.Errorf("500 响应泄露了内部细节: %s", rec.Body.String())
	}
}

func TestServer_ErrorLogsIncludeTraceID(t *testing.T) {
	var logBuf bytes.Buffer
	e := newTestServer(t, slog.New(slog.NewJSONHandler(&logBuf, nil)), false)

	rec := get(e, "/v1/widgets/missing")
	traceID := rec.Header().Get(httpserver.HeaderTraceID)
	if traceID == "" {
		t.Fatal("响应没有带 X-Trace-Id header")
	}
	if !strings.Contains(logBuf.String(), `"trace_id":"`+traceID+`"`) {
		t.Errorf("错误日志里没有 trace_id = %q，日志内容: %s", traceID, logBuf.String())
	}
}

func TestServer_APIDocs(t *testing.T) {
	e := newTestServer(t, discardLogger(), true)

	t.Run("openapi.yaml 返回 spec 原文件", func(t *testing.T) {
		rec := get(e, "/openapi.yaml")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "openapi: 3.2.0") {
			t.Errorf("body 不像是 openapi.yaml 的内容: %.100s", rec.Body.String())
		}
	})

	t.Run("docs 页面挂载 Redoc 并指向本项目的 openapi.yaml", func(t *testing.T) {
		assertDocsPage(t, get(e, "/docs"), "/openapi.yaml", "API 文档")
	})

	t.Run("业务 API 路由不带文档的 CSP", func(t *testing.T) {
		if csp := get(e, "/v1/widgets/missing").Header().Get(echo.HeaderContentSecurityPolicy); csp != "" {
			t.Errorf("业务 API 路由不应该带 CSP，实际 = %q", csp)
		}
	})

	t.Run("swagger 路由已移除", func(t *testing.T) {
		for _, path := range []string{"/swagger", "/swagger/index.html"} {
			if rec := get(e, path); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s status = %d, want 404（文档 UI 已统一到 /docs）", path, rec.Code)
			}
		}
	})
}

func TestServer_APIDocs_DisabledByConfig(t *testing.T) {
	e := newTestServer(t, discardLogger(), false)
	for _, path := range []string{"/openapi.yaml", "/docs"} {
		if rec := get(e, path); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404", path, rec.Code)
		}
	}
}

// 校验失败的 message 用 JSON 字段名，不带 Go 结构体名、字段名和 validator 的原始格式。
func TestServer_ValidationErrorUsesJSONFieldNames(t *testing.T) {
	e := newTestServer(t, discardLogger(), false)

	req := httptest.NewRequest(http.MethodPost, "/v1/widgets", strings.NewReader(`{"product_id":"x","quantity":0}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	body := decodeError(t, rec)
	if body.Code != "invalid_request" {
		t.Errorf("code = %q, want invalid_request", body.Code)
	}
	for _, want := range []string{"product_id", "quantity"} {
		if !strings.Contains(body.Message, want) {
			t.Errorf("message = %q，缺少字段 %s", body.Message, want)
		}
	}
	for _, leak := range []string{"widgetRequest", "ProductID", "Key:"} {
		if strings.Contains(body.Message, leak) {
			t.Errorf("message = %q，带出了 Go 侧的 %q", body.Message, leak)
		}
	}
}

// handler panic 由 Recover 渲染成固定文案的 500，panic 内容只进带 trace_id 的日志。
func TestServer_PanicRendersInternalErrorAndLogsTraceID(t *testing.T) {
	var logBuf bytes.Buffer
	e := newTestServer(t, slog.New(slog.NewJSONHandler(&logBuf, nil)), false)

	rec := get(e, "/v1/widgets/panic")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if body := decodeError(t, rec); body.Code != "internal_error" || strings.Contains(rec.Body.String(), "boom") {
		t.Errorf("panic 响应泄露了内部细节: %s", rec.Body.String())
	}
	traceID := rec.Header().Get(httpserver.HeaderTraceID)
	if traceID == "" || !strings.Contains(logBuf.String(), traceID) || !strings.Contains(logBuf.String(), "boom") {
		t.Errorf("日志应带 trace_id = %q 和 panic 内容，实际: %s", traceID, logBuf.String())
	}
}

// 指标的 route 标签必须是路由模板：带 ID 的路径和扫描器打出的 404 路径都不能成为标签值，
// 否则每个 ID、每个乱扫的路径各占一条时间序列。
func TestServer_MetricsRouteLabelIsRouteTemplate(t *testing.T) {
	e := newTestServer(t, discardLogger(), false)
	get(e, httpserver.APIPrefix+"/widgets/0193f0a2-0000-7000-8000-000000000001")
	get(e, "/no/such/path-1")
	get(e, "/no/such/path-2")

	body := get(e, "/metrics").Body.String()
	for _, leaked := range []string{"0193f0a2-0000-7000-8000-000000000001", "/no/such/path-1", "/no/such/path-2"} {
		if strings.Contains(body, leaked) {
			t.Errorf("/metrics 里出现了原始路径 %q，route 标签应该是路由模板", leaked)
		}
	}
	if want := `route="` + httpserver.APIPrefix + `/widgets/:id"`; !strings.Contains(body, want) {
		t.Errorf("/metrics 里没有 %s，带参数的路由应按模板计数", want)
	}
}

// declared 把 deps.Routes 注册的路由全部登记成没有门槛的访问声明：这些测试的路由是为测别的行为写的，不在
// api/openapi.yaml 里，前台 server 要求每条业务路由都有声明（access.go）。门槛本身见 access_test.go。
func declared(deps httpserver.Deps) httpserver.Deps {
	scratch := echo.New()
	g := scratch.Group(httpserver.APIPrefix)
	for _, register := range deps.Routes {
		register(g)
	}
	for _, r := range scratch.Router().Routes() {
		if strings.HasPrefix(r.Path, httpserver.APIPrefix+"/") && r.Method != echo.RouteNotFound {
			deps.Operations = append(deps.Operations, apispec.APIOperation{Method: r.Method, Route: r.Path})
		}
	}
	return deps
}

// Postgres 的 text 存不了 NUL，也不接受非法 UTF-8（22021）：请求里这样的字符串在入口就按 400 拒绝，不能到数据库变成 500。
// 请求体的每一层（指针、切片、map 的键和值、嵌套结构体、任意 JSON）和 URL 的路径、查询参数都要覆盖。
func TestServer_RejectsTextPostgresCannotStore(t *testing.T) {
	e := newTestServer(t, discardLogger(), false)
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/notes", strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	if rec := post(`{"title":"a\\u0000","tags":["x"],"meta":{"k":"v"},"items":[{"text":"ok"}],"extra":{"a":["b"]}}`); rec.Code != http.StatusNoContent {
		t.Fatalf("正常文本（含转义的反斜杠）status = %d, want 204: %s", rec.Code, rec.Body)
	}
	for name, body := range map[string]string{
		"指针":      `{"title":"a\u0000b"}`,
		"切片":      `{"tags":["ok","\u0000"]}`,
		"map 的值":  `{"meta":{"k":"\u0000"}}`,
		"map 的键":  `{"meta":{"\u0000":"v"}}`,
		"嵌套结构体":   `{"items":[{"text":"x\u0000"}]}`,
		"任意 JSON": `{"extra":{"a":["\u0000"]}}`,
	} {
		rec := post(body)
		if rec.Code != http.StatusBadRequest || decodeError(t, rec).Code != "invalid_request" {
			t.Errorf("%s：status = %d, body = %s, want 400 invalid_request", name, rec.Code, rec.Body)
		}
	}
	for _, path := range []string{"/v1/notes/a%00b", "/v1/notes/1?q=%00", "/v1/notes/1?q=%FF", "/v1/notes/%FF"} {
		if rec := get(e, path); rec.Code != http.StatusBadRequest || decodeError(t, rec).Code != "invalid_request" {
			t.Errorf("GET %s：status = %d, body = %s, want 400 invalid_request", path, rec.Code, rec.Body)
		}
	}
	if rec := get(e, "/v1/notes/1?q=%E4%BD%A0"); rec.Code != http.StatusOK {
		t.Errorf("正常的查询参数 status = %d", rec.Code)
	}
}
