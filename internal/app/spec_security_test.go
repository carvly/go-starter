package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"app.local/internal/platform/apispec"
)

// securitySpec 是检查鉴权写法用到的 spec 部分：根级 security 是没写 security 的操作继承的默认值。
type securitySpec struct {
	Security apispec.SecurityRequirements    `yaml:"security"`
	Paths    map[string]map[string]yaml.Node `yaml:"paths"`
}

// specOp 是一个操作生效的 security（按 apispec.EffectiveSecurity，与前台访问声明同一条继承规则）和它声明的响应码。
type specOp struct {
	where     string
	method    string
	security  apispec.SecurityRequirements
	responses map[string]yaml.Node
}

func specOps(t *testing.T, data []byte) []specOp {
	t.Helper()
	var s securitySpec
	if err := yaml.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	var ops []specOp
	for path, items := range s.Paths {
		for method, node := range items {
			if !isHTTPMethod(method) {
				continue
			}
			var op struct {
				Responses map[string]yaml.Node `yaml:"responses"`
			}
			if err := node.Decode(&op); err != nil {
				t.Fatal(err)
			}
			security, err := apispec.EffectiveSecurity(s.Security, node)
			if err != nil {
				t.Fatal(err)
			}
			ops = append(ops, specOp{where: strings.ToUpper(method) + " " + path, method: method, security: security, responses: op.Responses})
		}
	}
	return ops
}

// optionalAuthProblems 检查"登录可选"（生效的 security 同时有空要求 {} 和非空要求，与顺序无关；操作没写 security 时
// 继承根级）的操作：只能是 GET，且要声明 401。登录可选只用于读操作：写操作是用户以自己的身份做的事，令牌失效时客户端不能
// 把它改成匿名重做，要么必须登录、要么不读身份；带了无效令牌时返回 401，客户端要知道（docs/agents/auth.md 的"给操作加鉴权"）。
func optionalAuthProblems(t *testing.T, data []byte) []string {
	t.Helper()
	var problems []string
	for _, op := range specOps(t, data) {
		anonymous, authenticated := false, false
		for _, req := range op.security {
			if len(req) == 0 {
				anonymous = true
			} else {
				authenticated = true
			}
		}
		if !anonymous || !authenticated {
			continue
		}
		if op.method != "get" {
			problems = append(problems, fmt.Sprintf("api/openapi.yaml 的 %s 是登录可选（security 同时有 {} 和 bearerAuth，"+
				"或继承了这样的根级 security），但不是 GET：登录可选只用于读操作，写操作改成必须登录（去掉 {}）或不读身份（security: []）", op.where))
		}
		if _, ok := op.responses["401"]; !ok {
			problems = append(problems, fmt.Sprintf("api/openapi.yaml 的 %s 是登录可选，但没有声明 401：带了无效令牌时返回 401，"+
				`加上 "401": {$ref: "#/components/responses/Unauthorized"}`, op.where))
		}
	}
	return problems
}

// gateProblems 检查声明了门槛（security 的角色 recent_auth、member）的操作：要声明 401 和 403，客户端要知道这两种拒绝。
// 门槛写法本身（角色名、不能和 {} 并存、根级不能带角色）由 apispec.ParseAPIOperations 检查。
func gateProblems(t *testing.T, data []byte) []string {
	t.Helper()
	var problems []string
	for _, op := range specOps(t, data) {
		gated := false
		for _, req := range op.security {
			for _, roles := range req {
				gated = gated || len(roles) > 0
			}
		}
		if !gated {
			continue
		}
		for _, code := range []string{"401", "403"} {
			if _, ok := op.responses[code]; !ok {
				problems = append(problems, fmt.Sprintf("api/openapi.yaml 的 %s 声明了门槛（%v），但没有声明 %s："+
					`加上 "401": {$ref: "#/components/responses/Unauthorized"}、"403": {$ref: "#/components/responses/Forbidden"}`, op.where, op.security, code))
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

func TestOpenAPISpec_AccessDeclarations(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apispec.ParseAPIOperations(data); err != nil {
		t.Error(err)
	}
	for _, p := range gateProblems(t, data) {
		t.Error(p)
	}
}

func TestGateProblems_ReportsEachMistake(t *testing.T) {
	got := strings.Join(gateProblems(t, []byte(`
paths:
  /a:
    get: {security: [{bearerAuth: [member]}], responses: {"401": {}, "403": {}}}
    post: {security: [{bearerAuth: [recent_auth]}], responses: {"401": {}}}
  /b:
    put: {security: [{bearerAuth: [member]}], responses: {"403": {}}}
    delete: {security: [{bearerAuth: []}], responses: {}}
`)), "\n")
	for _, want := range []string{"POST /a 声明了门槛", "没有声明 403", "PUT /b 声明了门槛", "没有声明 401"} {
		if !strings.Contains(got, want) {
			t.Errorf("缺少 %q：\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"GET /a", "DELETE /b"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("不该报 %q：\n%s", unwanted, got)
		}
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

// 启动时（NewInfra）解析两份内嵌 spec：写错时进程拒绝启动，之后的 adminOperations、apiOperations 不会再失败。
func TestCheckEmbeddedSpecs(t *testing.T) {
	if err := checkEmbeddedSpecs(); err != nil {
		t.Fatal(err)
	}
}
