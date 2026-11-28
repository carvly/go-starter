package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"go.yaml.in/yaml/v4"

	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/tracing"
)

// specHeaderParams 是 api/openapi.yaml 里声明的全部请求头参数（components.parameters 和各操作内联的）。
func specHeaderParams(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	type param struct {
		Name string `yaml:"name"`
		In   string `yaml:"in"`
	}
	var doc struct {
		Components struct {
			Parameters map[string]param `yaml:"parameters"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var names []string
	add := func(p param) {
		if p.In == "header" && !slices.Contains(names, p.Name) {
			names = append(names, p.Name)
		}
	}
	for _, p := range doc.Components.Parameters {
		add(p)
	}
	for _, ops := range readSpec(t, "openapi.yaml").Paths {
		for method, node := range ops {
			if !isHTTPMethod(method) {
				continue
			}
			var op struct {
				Parameters []param `yaml:"parameters"`
			}
			if err := node.Decode(&op); err != nil {
				t.Fatal(err)
			}
			for _, p := range op.Parameters {
				add(p)
			}
		}
	}
	slices.Sort(names)
	return names
}

// spec 里声明的请求头，跨域的前端都要能发：漏进 CORS 白名单（internal/platform/httpserver/server.go 的 New），
// 预检就会拒绝，而同源的测试和 App 都发现不了。
func TestCORS_AllowsEveryHeaderParameterInSpec(t *testing.T) {
	headers := specHeaderParams(t)
	if len(headers) == 0 {
		t.Fatal("api/openapi.yaml 里没有找到请求头参数，解析方式可能过时了")
	}
	cfg := baseTestConfig()
	e, err := httpserver.New(httpserver.Deps{Tracer: tracing.Disabled(), Logger: discardLogger(), HTTP: cfg.HTTP, CORS: cfg.CORS,
		Routes: []func(*echo.Group){func(*echo.Group) {}}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodOptions, "/v1/anything", nil)
	req.Header.Set(echo.HeaderOrigin, cfg.CORS.AllowOrigins[0])
	req.Header.Set(echo.HeaderAccessControlRequestMethod, http.MethodPost)
	req.Header.Set(echo.HeaderAccessControlRequestHeaders, strings.ToLower(strings.Join(headers, ",")))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	allowed := strings.ToLower(rec.Header().Get(echo.HeaderAccessControlAllowHeaders))
	for _, h := range headers {
		if !strings.Contains(allowed, strings.ToLower(h)) {
			t.Errorf("api/openapi.yaml 声明了请求头 %s，CORS 没有放行（Access-Control-Allow-Headers = %q）：加进 internal/platform/httpserver/server.go 的 AllowHeaders", h, allowed)
		}
	}
}
