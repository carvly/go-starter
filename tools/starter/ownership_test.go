package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestOwnershipDriftDetectsPermissionChange(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"internal/modules/user/module.go":                 "package user\n",
		"internal/modules/user/adminapi/oapi/config.yaml": "include-tags: [users]\n",
		"internal/modules/user/httpapi/oapi/config.yaml":  "include-tags: [user]\n",
		"api/admin.yaml": `openapi: 3.2.0
paths:
  /users:
    get:
      operationId: listUsers
      tags: [users]
      x-permission: user:read
      responses:
        "200":
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/User"
components:
  schemas:
    User:
      type: object
`,
		"api/openapi.yaml": "openapi: 3.2.0\npaths: {}\n",
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.email=test@example.com", "-c", "user.name=test", "commit", "-qm", "base"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "api/admin.yaml"), []byte(strings.Replace(files["api/admin.yaml"], "user:read", "user:write", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	problems, err := ownershipDrift(root, "HEAD", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) == 0 {
		t.Fatal("expected permission drift")
	}
}

// 项目提前同步了目标版本对 starter 操作和 schema 的改动（如移植上游修复），合并后不需要对齐，不算漂移；和目标版本
// 不同的改动照样报出。
func TestOwnershipDriftIgnoresItemsMatchingTarget(t *testing.T) {
	root := t.TempDir()
	spec := `openapi: 3.2.0
paths:
  /users:
    get:
      operationId: listUsers
      tags: [users]
      x-permission: user:read
      responses:
        "200":
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/User"
components:
  schemas:
    User:
      type: object
`
	upstream := strings.Replace(strings.Replace(spec, "user:read", "user:list", 1), "type: object", "type: object\n      description: 上游", 1)
	g := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.email=t@e", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	writeFiles(t, root, map[string]string{
		"internal/modules/user/module.go":                 "package user\n",
		"internal/modules/user/adminapi/oapi/config.yaml": "include-tags: [users]\n",
		"api/admin.yaml":   spec,
		"api/openapi.yaml": "openapi: 3.2.0\npaths: {}\n",
	})
	g("init", "-q")
	g("add", "-A")
	g("commit", "-qm", "base")
	g("tag", "v0.1.0")
	g("checkout", "-q", "-b", "starter")
	writeFiles(t, root, map[string]string{"api/admin.yaml": upstream})
	g("commit", "-qam", "starter")
	g("tag", "v0.2.0")
	g("checkout", "-q", "-")

	writeFiles(t, root, map[string]string{"api/admin.yaml": upstream})
	if problems, err := ownershipDrift(root, "v0.1.0", "v0.2.0"); err != nil || len(problems) != 0 {
		t.Fatalf("已和目标版本相同的不算漂移，实际 problems=%v err=%v", problems, err)
	}
	writeFiles(t, root, map[string]string{"api/admin.yaml": strings.Replace(upstream, "user:list", "user:write", 1)})
	problems, err := ownershipDrift(root, "v0.1.0", "v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(problems, ",") != "api/admin.yaml: starter operation changed: GET /users" {
		t.Fatalf("和目标版本不同的改动应报出，实际 %v", problems)
	}
}

// starter 仓库里的文件默认都归 starter：没登记过的新文件（这里的 deploy/render.sh、file 模块）同样归 starter，升级时取目标
// 版本；只有共享清单里的、派生文件、锁文件和项目自己的工作流不算。
func TestStarterOwnedPathsDefaultsToStarterExceptShared(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"starter-shared.txt":                      "# 注释\napi/openapi.yaml\nproject/\ninternal/app/modules.go\n",
		"Makefile":                                "",
		"api/openapi.yaml":                        "",
		"project/ci/env":                          "",
		"internal/app/modules.go":                 "",
		"internal/app/adapters_file_user.go":      "",
		"internal/modules/file/module.go":         "package file\n",
		"internal/modules/file/module.yaml":       "web_paths:\n  - web/admin/src/features/file\n",
		"web/admin/src/features/file/upload.ts":   "",
		"web/admin/src/features/file/meta.gen.ts": "",
		"web/admin/pnpm-lock.yaml":                "",
		"go.sum":                                  "",
		"deploy/render.sh":                        "",
		".github/workflows/project-smoke.yml":     "",
	})
	got, err := starterOwnedPaths(root, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Makefile", "deploy/render.sh", "internal/app/adapters_file_user.go", "internal/modules/file/module.go",
		"internal/modules/file/module.yaml", "starter-shared.txt", "web/admin/src/features/file/upload.ts"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("starterOwnedPaths = %v, want %v", got, want)
	}
}

func TestStarterOwnedPathsExcludesRemovedModules(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"starter-shared.txt":                   "internal/app/modules.go\napi/openapi.yaml\n",
		"internal/app/modules.go":              "package app\nfunc build() {\n\tcrewM := crew.New()\n\tshipM := ship.New()\n}\n",
		"api/openapi.yaml":                     "openapi: 3.2.0\npaths: {}\n",
		"internal/modules/crew/module.go":      "package crew\n",
		"internal/modules/crew/module.yaml":    "web_paths:\n  - web/admin/src/features/crew\n",
		"internal/modules/crew/domain/x.go":    "package domain\n",
		"web/admin/src/features/crew/page.tsx": "",
		"internal/modules/ship/module.go":      "package ship\n",
		"internal/modules/ship/module.yaml":    "web_paths: []\n",
	})
	got, err := starterOwnedPaths(root, "", "", []string{"crew"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"internal/modules/ship/module.go", "internal/modules/ship/module.yaml", "starter-shared.txt"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("starterOwnedPaths = %v, want %v（已删除模块的目录和页面不算 starter 文件）", got, want)
	}
}

func TestOwnershipDriftComparesStarterTagDefinitions(t *testing.T) {
	root := t.TempDir()
	base := `openapi: 3.2.0
tags:
  - name: user
    description: |
      ## 微信小程序登录
  - name: billing
    description: |
      ## 下单

      前置：已登录，见 [微信小程序登录](#/user/微信小程序登录)。
paths: {}
`
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("internal/modules/user/module.go", "package user\n")
	write("internal/modules/billing/module.go", "package billing\n")
	write("internal/modules/user/httpapi/oapi/config.yaml", "include-tags: [user]\n")
	write("internal/modules/billing/httpapi/oapi/config.yaml", "include-tags: [billing]\n")
	write("api/openapi.yaml", base)
	write("api/admin.yaml", "openapi: 3.2.0\npaths: {}\n")
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.email=test@example.com", "-c", "user.name=test", "commit", "-qm", "base"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	// 项目删掉 user 模块：tag 定义没了，billing 场景里指向它的链接退化为纯文字。
	if err := os.RemoveAll(filepath.Join(root, "internal/modules/user")); err != nil {
		t.Fatal(err)
	}
	write("starter-removed.yaml", "removed_modules: [user]\n")
	removed, err := removeFromSpec(base, []string{"user"})
	if err != nil {
		t.Fatal(err)
	}
	write("api/openapi.yaml", removed)
	problems, err := ownershipDrift(root, "HEAD", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 {
		t.Fatalf("删除模块造成的链接退化不算改动，实际报了 %v", problems)
	}

	write("api/openapi.yaml", strings.Replace(removed, "## 下单", "## 下单与支付", 1))
	problems, err = ownershipDrift(root, "HEAD", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(problems, "\n") != "api/openapi.yaml: starter tag changed: billing" {
		t.Fatalf("项目改了 starter tag 的描述应报出，实际 %v", problems)
	}

	// 操作和 schema 的描述里指向被删模块的链接同样会退化，不算改动。
	write("api/openapi.yaml", strings.Replace(removed, "#/user/微信小程序登录", "#/user/改过", 1))
	if problems, err = ownershipDrift(root, "HEAD", "HEAD"); err != nil || len(problems) != 0 {
		t.Fatalf("退化后的链接目标不参与比较，实际 problems=%v err=%v", problems, err)
	}
}

func TestOwnershipDriftUnlinksOperationsAndSchemasPerSpec(t *testing.T) {
	root := t.TempDir()
	// 被删的 audit 模块只有后台 tag user；前台的 user 属于保留的 user 模块，前台链接不能跟着退化。
	base := `openapi: 3.2.0
tags:
  - name: user
  - name: billing
paths:
  /orders:
    post:
      operationId: createOrder
      tags: [billing]
      description: 先 [登录](#/user/nativelogin)，再看 [日志](#/audit/listlogs)。
      responses:
        "200":
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/Order"
components:
  schemas:
    Order:
      type: object
      description: 见 [日志](#/audit)。
`
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("internal/modules/user/module.go", "package user\n")
	write("internal/modules/billing/module.go", "package billing\n")
	write("internal/modules/audit/module.go", "package audit\n")
	write("internal/modules/user/httpapi/oapi/config.yaml", "include-tags: [user]\n")
	write("internal/modules/billing/httpapi/oapi/config.yaml", "include-tags: [billing]\n")
	write("internal/modules/audit/httpapi/oapi/config.yaml", "include-tags: [audit]\n")
	write("internal/modules/audit/adminapi/oapi/config.yaml", "include-tags: [user]\n")
	write("api/openapi.yaml", base)
	write("api/admin.yaml", "openapi: 3.2.0\npaths: {}\n")
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.email=test@example.com", "-c", "user.name=test", "commit", "-qm", "base"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.RemoveAll(filepath.Join(root, "internal/modules/audit")); err != nil {
		t.Fatal(err)
	}
	write("starter-removed.yaml", "removed_modules: [audit]\n")
	removed, err := removeFromSpec(base, []string{"audit"})
	if err != nil {
		t.Fatal(err)
	}
	write("api/openapi.yaml", removed)
	problems, err := ownershipDrift(root, "HEAD", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 {
		t.Fatalf("操作和 schema 描述里的链接退化不算改动，实际报了 %v", problems)
	}

	write("api/openapi.yaml", strings.Replace(removed, "#/user/nativelogin", "#/user/logout", 1))
	problems, err = ownershipDrift(root, "HEAD", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(problems, "\n") != "api/openapi.yaml: starter operation changed: POST /orders" {
		t.Fatalf("后台被删的 tag 不能让前台同名 tag 的链接退化，实际 %v", problems)
	}
}

// starter 模块的 include-tags 列出多个 tag 时（根 tag 和子 tag），每个 tag 下的操作都归 starter。
func TestOwnershipDriftCoversEveryIncludedTag(t *testing.T) {
	root := t.TempDir()
	spec := `openapi: 3.2.0
tags: [{name: users}, {name: users-roles, parent: users}]
paths:
  /roles:
    get:
      operationId: listRoles
      tags: [users-roles]
      x-permission: role:read
`
	writeFiles(t, root, map[string]string{
		"internal/modules/user/module.go":                 "package user\n",
		"internal/modules/user/adminapi/oapi/config.yaml": "include-tags: [users, users-roles]\n",
		"api/admin.yaml":   spec,
		"api/openapi.yaml": "openapi: 3.2.0\npaths: {}\n",
	})
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.email=test@example.com", "-c", "user.name=test", "commit", "-qm", "base"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	writeFiles(t, root, map[string]string{"api/admin.yaml": strings.Replace(spec, "role:read", "role:write", 1)})
	problems, err := ownershipDrift(root, "HEAD", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) == 0 {
		t.Fatal("子 tag 下的 starter 操作被改了，应报告漂移")
	}
}
