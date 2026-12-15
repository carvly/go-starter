package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func testRepository(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"internal/app/modules.go": `package app
var moduleRequires = map[string][]string{"beta": {"gamma"}}
type Modules struct {
	Alpha *alpha.Module
	Beta  *beta.Module
	Gamma *gamma.Module
	Staff *staff.Module
}
func build() {
	alphaM := alpha.New()
	betaM := beta.New(alphaM)
	gammaM := gamma.New(betaM)
	staffM := staff.New()
}
func (m *Modules) adminAuth() {
	m.Staff.AdminGuard()
}
`,
		"internal/app/adapters_beta_alpha.go":   "package app\n",
		"internal/app/beta_integration_test.go": "package app\nimport _ \"app.local/internal/modules/beta\"\n",
		"internal/app/module_configs.go":        "package app\n",
		"internal/app/migrate.go":               "package app\n",
		"api/openapi.yaml":                      "openapi: 3.2.0\npaths: {}\n",
		"api/admin.yaml":                        "openapi: 3.2.0\npaths: {}\n",
	}
	for _, module := range []string{"alpha", "beta", "gamma", "staff"} {
		files["internal/modules/"+module+"/module.go"] = "package " + module + "\n"
		files["internal/modules/"+module+"/module.yaml"] = "web_paths: []\n"
	}
	files["internal/modules/beta/module.yaml"] = "web_paths:\n  - web/admin/src/routes/_authed/betas\n"
	files["internal/modules/beta/adminapi/oapi/config.yaml"] = "include-tags: [betas]\n"
	files["internal/modules/staff/module.yaml"] = "web_paths:\n  - web/admin/src/features/auth\n  - web/admin/src/features/home\n  - web/admin/src/routes/_authed/accounts\n"
	// 登记的路径要有文件（删除计划要求每一项都覆盖到文件）；不是 .ts/.tsx，不算路由，测试仓库不需要路由树。
	for _, dir := range []string{"web/admin/src/routes/_authed/betas", "web/admin/src/features/auth", "web/admin/src/features/home", "web/admin/src/routes/_authed/accounts"} {
		files[dir+"/.keep"] = ""
	}
	writeFiles(t, root, files)
	return root
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// routeRepository 是一个有后台路由的测试仓库：user 提供 /users/$id 布局，delta 只挂了一个页签，构造行不引用 userM，
// 也没写 moduleRequires。路由树取自 modinfo 的测试数据（真实生成器生成），tab 是 delta 登记的页签文件。
func routeRepository(t *testing.T, tree string, register bool) string {
	t.Helper()
	root := t.TempDir()
	const routes = "web/admin/src/routes/"
	dir := filepath.Join("..", "modinfo", "testdata", "routes", tree)
	content, err := os.ReadFile(filepath.Join(dir, "routeTree.gen.ts"))
	if err != nil {
		t.Fatal(err)
	}
	list, err := os.ReadFile(filepath.Join(dir, "files.txt"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"internal/app/modules.go":            "package app\nfunc build() {\n\tuserM := user.New()\n\tdeltaM := delta.New()\n}\n",
		"api/openapi.yaml":                   "openapi: 3.2.0\npaths: {}\n",
		"internal/modules/user/module.go":    "package user\n",
		"internal/modules/user/module.yaml":  "web_paths:\n  - " + routes + "_authed/users/$id.tsx\n  - " + routes + "_authed/users/$id/index.tsx\n",
		"internal/modules/delta/module.go":   "package delta\n",
		"internal/modules/delta/module.yaml": "web_paths: []\n",
		"web/admin/src/routeTree.gen.ts":     string(content),
	}
	if register {
		files["internal/modules/delta/module.yaml"] = "web_paths:\n  - " + routes + "_authed/users/$id/delta.tsx\n"
	}
	for f := range strings.FieldsSeq(string(list)) {
		files[routes+f] = ""
	}
	writeFiles(t, root, files)
	return root
}

func TestComputeRemovesTabsMountedOnRemovedModule(t *testing.T) {
	plan, err := compute(repository{root: routeRepository(t, "directory", true)}, []string{"user"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.Modules, []string{"delta", "user"}) {
		t.Fatalf("删除 user 的闭包 = %v，挂在用户详情上的 delta 也要删，否则留下孤儿页面", plan.Modules)
	}
	if !slices.Contains(plan.Paths, "web/admin/src/routes/_authed/users/$id/delta.tsx") {
		t.Fatalf("paths = %v，缺少 delta 的页签", plan.Paths)
	}
}

func TestComputeRejectsUnregisteredTab(t *testing.T) {
	_, err := compute(repository{root: routeRepository(t, "directory", false)}, []string{"user"})
	if err == nil || !strings.Contains(err.Error(), "users/$id/delta.tsx") {
		t.Fatalf("err = %v，页签没登记到任何模块时应报错", err)
	}
}

func TestComputeRejectsStaleRouteTree(t *testing.T) {
	root := routeRepository(t, "directory", true)
	writeFiles(t, root, map[string]string{"web/admin/src/routes/_authed/users/$id/billing.tsx": ""})
	_, err := compute(repository{root: root}, []string{"user"})
	if err == nil || !strings.Contains(err.Error(), "pnpm gen:routes") {
		t.Fatalf("err = %v，路由树没重新生成时应报错并提示 pnpm gen:routes", err)
	}
}

// TestRepositoryWebOwnership 对真实仓库跑删除计划的全部前提校验：web_paths 互不重叠、挂在有主路由下的路由都有主、
// 路由树与 src/routes 一致且能解析。生成器升级改了输出格式时，这里当场失败。
func TestRepositoryWebOwnership(t *testing.T) {
	if _, err := compute(repository{root: filepath.Join("..", "..")}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestComputeOrderClosure(t *testing.T) {
	plan, err := compute(repository{root: testRepository(t)}, []string{"beta"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.Modules, []string{"beta", "gamma"}) {
		t.Fatalf("modules = %v", plan.Modules)
	}
	for _, path := range []string{"internal/modules/beta/", "internal/modules/gamma/", "internal/app/adapters_beta_alpha.go", "web/admin/src/routes/_authed/betas"} {
		if !slices.Contains(plan.Paths, path) {
			t.Errorf("paths 缺少 %s", path)
		}
	}
	if slices.Contains(plan.Paths, "internal/modules/alpha/") {
		t.Error("删除 beta 不应删除 alpha")
	}
	if plan.AdminSurface {
		t.Error("删除 beta 不应移除整个后台接入面")
	}
}

// 声明了会员门槛的模块，构造行里看不出依赖会员提供方：删除提供方时从 spec 推导出来，一起删除。
func TestComputeRemovesModulesGatedByMembership(t *testing.T) {
	root := testRepository(t)
	writeFiles(t, root, map[string]string{
		"internal/modules/alpha/module.go":                "package alpha\nfunc (m *Module) Membership() httpserver.Membership { return nil }\n",
		"internal/modules/staff/httpapi/oapi/config.yaml": "include-tags: [crew]\n",
		"api/openapi.yaml": `openapi: 3.2.0
security: [{bearerAuth: []}]
tags: [{name: crew}]
paths:
  /crew/plain: {get: {tags: [crew]}}
  /crew/pro: {get: {tags: [crew], security: [{bearerAuth: [member]}]}}
`,
	})
	plan, err := compute(repository{root: root}, []string{"alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(plan.Modules, "staff") {
		t.Fatalf("modules = %v：staff 的 tag 有会员门槛，删除会员的提供方 alpha 时要一起删", plan.Modules)
	}

	// 门槛声明在模块的子 tag 下：同样属于这个模块。
	writeFiles(t, root, map[string]string{
		"internal/modules/staff/httpapi/oapi/config.yaml": "include-tags: [crew, crew-pro]\n",
		"api/openapi.yaml": `openapi: 3.2.0
tags: [{name: crew}, {name: crew-pro, parent: crew}]
paths:
  /crew/pro: {get: {tags: [crew-pro], security: [{bearerAuth: [member]}]}}
`,
	})
	plan, err = compute(repository{root: root}, []string{"alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(plan.Modules, "staff") {
		t.Fatalf("modules = %v：staff 子 tag 下的操作有会员门槛，同样依赖 alpha", plan.Modules)
	}

	// 没有会员门槛时不产生依赖。
	writeFiles(t, root, map[string]string{"api/openapi.yaml": "openapi: 3.2.0\ntags: [{name: crew}]\npaths:\n  /crew/plain: {get: {tags: [crew]}}\n"})
	plan, err = compute(repository{root: root}, []string{"alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(plan.Modules, "staff") {
		t.Fatalf("modules = %v：没有会员门槛时 staff 不依赖 alpha", plan.Modules)
	}

	// 有会员门槛却没有提供方：报错，而不是悄悄不推导。
	writeFiles(t, root, map[string]string{
		"internal/modules/alpha/module.go": "package alpha\n",
		"api/openapi.yaml":                 "openapi: 3.2.0\ntags: [{name: crew}]\npaths:\n  /crew/pro: {get: {tags: [crew], security: [{bearerAuth: [member]}]}}\n",
	})
	if _, err := compute(repository{root: root}, []string{"alpha"}); err == nil || !strings.Contains(err.Error(), "没有模块提供会员") {
		t.Fatalf("err = %v", err)
	}
}

func TestComputeStaffRemovesAdminSurface(t *testing.T) {
	plan, err := compute(repository{root: testRepository(t)}, []string{"staff"})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.AdminSurface {
		t.Fatal("删除 staff 应移除后台接入面")
	}
	for _, path := range []string{"web/admin/src/features/auth", "web/admin/src/features/home", "web/admin/src/routes/_authed/accounts"} {
		if !slices.Contains(plan.Paths, path) {
			t.Errorf("paths 缺少 staff 声明的 %s", path)
		}
	}
}

func TestClosureRejectsUnknownModule(t *testing.T) {
	if _, err := closure([]string{"user"}, nil, []string{"missing"}); err == nil {
		t.Fatal("unknown module should fail")
	}
}

// 宿主登记整个目录、挂靠模块登记目录里的页签：一个文件两个主人，删除宿主时整个目录被删掉，挂靠模块的文件跟着没了。
func TestComputeRejectsOverlappingWebPaths(t *testing.T) {
	root := routeRepository(t, "directory", true)
	writeFiles(t, root, map[string]string{"internal/modules/user/module.yaml": "web_paths:\n  - web/admin/src/routes/_authed/users\n"})
	_, err := compute(repository{root: root}, []string{"user"})
	if err == nil || !strings.Contains(err.Error(), "重叠") {
		t.Fatalf("err = %v，期望报 web_paths 重叠", err)
	}
}

func TestComputeRejectsWebPathWithoutFiles(t *testing.T) {
	root := routeRepository(t, "directory", true)
	writeFiles(t, root, map[string]string{"internal/modules/delta/module.yaml": "web_paths:\n  - web/admin/src/routes/_authed/users/$id/delta.tsx\n  - web/admin/src/features/delta\n"})
	_, err := compute(repository{root: root}, []string{"user"})
	if err == nil || !strings.Contains(err.Error(), "web/admin/src/features/delta") {
		t.Fatalf("err = %v，期望报登记路径没有对应的文件", err)
	}
}
