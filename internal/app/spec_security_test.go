package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// securitySpec 是检查鉴权写法用到的 spec 部分：根级 security 是没写 security 的操作继承的默认值。
type securitySpec struct {
	Security []map[string][]string           `yaml:"security"`
	Paths    map[string]map[string]yaml.Node `yaml:"paths"`
}

// optionalAuthProblems 检查"登录可选"（生效的 security 同时有空要求 {} 和非空要求，与顺序无关；操作没写 security 时
// 继承根级）的操作：只能是 GET，且要声明 401。登录可选只用于读操作：写操作是用户以自己的身份做的事，令牌失效时客户端不能
// 把它改成匿名重做，要么必须登录、要么不读身份；带了无效令牌时返回 401，客户端要知道（docs/agents/auth.md 的"给操作加鉴权"）。
func optionalAuthProblems(t *testing.T, data []byte) []string {
	t.Helper()
	var s securitySpec
	if err := yaml.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	var problems []string
	for path, ops := range s.Paths {
		for method, node := range ops {
			if !isHTTPMethod(method) {
				continue
			}
			var op struct {
				Security  *[]map[string][]string `yaml:"security"`
				Responses map[string]yaml.Node   `yaml:"responses"`
			}
			if err := node.Decode(&op); err != nil {
				t.Fatal(err)
			}
			security := s.Security
			if op.Security != nil {
				security = *op.Security
			}
			anonymous, authenticated := false, false
			for _, req := range security {
				if len(req) == 0 {
					anonymous = true
				} else {
					authenticated = true
				}
			}
			if !anonymous || !authenticated {
				continue
			}
			where := strings.ToUpper(method) + " " + path
			if method != "get" {
				problems = append(problems, fmt.Sprintf("api/openapi.yaml 的 %s 是登录可选（security 同时有 {} 和 bearerAuth，"+
					"或继承了这样的根级 security），但不是 GET：登录可选只用于读操作，写操作改成必须登录（去掉 {}）或不读身份（security: []）", where))
			}
			if _, ok := op.Responses["401"]; !ok {
				problems = append(problems, fmt.Sprintf("api/openapi.yaml 的 %s 是登录可选，但没有声明 401：带了无效令牌时返回 401，"+
					`加上 "401": {$ref: "#/components/responses/Unauthorized"}`, where))
			}
		}
	}
	return problems
}

func TestOpenAPISpec_OptionalAuthOnlyOnGet(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range optionalAuthProblems(t, data) {
		t.Error(p)
	}
}

func TestOptionalAuthProblems_ReportsEachMistake(t *testing.T) {
	ok401 := `responses: {"401": {description: x}}`
	got := strings.Join(optionalAuthProblems(t, []byte(`
paths:
  /a:
    get: {security: [{}, {bearerAuth: []}], `+ok401+`}
    post: {security: [{}, {bearerAuth: []}], `+ok401+`}
  /b:
    put: {security: [{bearerAuth: []}, {}], `+ok401+`}
    delete: {security: [], `+ok401+`}
    patch: {`+ok401+`}
  /c:
    get: {security: [{}, {bearerAuth: []}]}
`)), "\n")
	for _, want := range []string{"POST /a 是登录可选", "PUT /b 是登录可选", "GET /c 是登录可选，但没有声明 401"} {
		if !strings.Contains(got, want) {
			t.Errorf("缺少 %q：\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"GET /a", "DELETE /b", "PATCH /b"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("不该报 %q：\n%s", unwanted, got)
		}
	}

	// 根级 security 写成登录可选：没写 security 的写操作继承它，同样报出。
	got = strings.Join(optionalAuthProblems(t, []byte(`
security: [{}, {bearerAuth: []}]
paths:
  /d:
    post: {`+ok401+`}
    get: {`+ok401+`}
    put: {security: [{bearerAuth: []}], `+ok401+`}
`)), "\n")
	if !strings.Contains(got, "POST /d") || strings.Contains(got, "GET /d") || strings.Contains(got, "PUT /d") {
		t.Errorf("根级继承：\n%s", got)
	}
}
