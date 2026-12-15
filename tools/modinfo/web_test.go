package modinfo

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestOwns(t *testing.T) {
	for _, c := range []struct {
		p, file string
		want    bool
	}{
		{"web/admin/src/routes/_authed/users", "web/admin/src/routes/_authed/users/index.tsx", true},
		{"web/admin/src/routes/_authed/users", "web/admin/src/routes/_authed/users", true},
		{"web/admin/src/routes/_authed/users", "web/admin/src/routes/_authed/users-import.tsx", false},
		{"web/admin/src/routes/_authed/users", "web/admin/src/routes/_authed/users.$id.orders.tsx", false},
		{"internal/modules/user/", "internal/modules/user/module.go", true},
		{"internal/modules/user/", "internal/modules/users/module.go", false},
	} {
		if got := Owns(c.p, c.file); got != c.want {
			t.Errorf("Owns(%q, %q) = %t，期望 %t", c.p, c.file, got, c.want)
		}
	}
}

func TestWebOwnersRejectsOverlap(t *testing.T) {
	const dir = "web/admin/src/routes/_authed/users"
	for name, other := range map[string]string{"相同": dir, "下级": dir + "/$id/billing.tsx", "上级": "web/admin/src/routes/_authed"} {
		t.Run(name, func(t *testing.T) {
			_, err := WebOwners(map[string]Manifest{"user": {WebPaths: []string{dir}}, "billing": {WebPaths: []string{other}}})
			if err == nil || !strings.Contains(err.Error(), "重叠") {
				t.Fatalf("WebOwners = %v，期望报重叠", err)
			}
		})
	}
	owners, err := WebOwners(map[string]Manifest{
		"user":    {WebPaths: []string{dir + "/$id.tsx"}},
		"billing": {WebPaths: []string{dir + "/$id/billing.tsx", "web/admin/src/routes/_authed/users-import.tsx"}},
	})
	if err != nil || len(owners) != 3 {
		t.Fatalf("不重叠的登记 = %v, %v", owners, err)
	}
}

// loadRoutes 读取 testdata/routes/<name>：路由树由真实的 TanStack 生成器生成，files.txt 是当时 src/routes 下的文件。
func loadRoutes(t *testing.T, name string) (mapSource, []string) {
	t.Helper()
	tree, err := os.ReadFile(filepath.Join("testdata", "routes", name, "routeTree.gen.ts"))
	if err != nil {
		t.Fatal(err)
	}
	list, err := os.ReadFile(filepath.Join("testdata", "routes", name, "files.txt"))
	if err != nil {
		t.Fatal(err)
	}
	src := mapSource{RouteTree: string(tree)}
	files := []string{RouteTree}
	for f := range strings.FieldsSeq(string(list)) {
		src[RoutesDir+f] = ""
		files = append(files, RoutesDir+f)
	}
	return src, files
}

func TestRouteDependencies(t *testing.T) {
	const r = RoutesDir + "_authed/"
	for _, c := range []struct {
		name       string
		host, tab  []string // user、delta 登记的路由文件
		unregister string   // 从 delta 的登记里拿掉它，应报"没有登记"
	}{
		{"directory", []string{r + "users/$id.tsx", r + "users/$id/index.tsx"}, []string{r + "users/$id/delta.tsx"}, r + "users/$id/delta.tsx"},
		{"flat", []string{r + "users.$id.tsx"}, []string{r + "users.$id.delta.tsx"}, r + "users.$id.delta.tsx"},
		{"mixed", []string{r + "users/$id.tsx"}, []string{r + "users.$id.delta.tsx"}, r + "users.$id.delta.tsx"},
		// delta 自己的无路径布局夹在中间：布局和页签都归 delta；布局没登记时同样报错。
		{"pathless", []string{r + "users/$id.tsx"}, []string{r + "users/$id/_ext.tsx", r + "users/$id/_ext/delta.tsx"}, r + "users/$id/_ext.tsx"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src, files := loadRoutes(t, c.name)
			parents, err := RouteParents(src, files)
			if err != nil {
				t.Fatal(err)
			}
			owners, err := WebOwners(map[string]Manifest{"user": {WebPaths: c.host}, "delta": {WebPaths: c.tab}})
			if err != nil {
				t.Fatal(err)
			}
			deps, err := RouteDependencies(parents, owners)
			if err != nil || !slices.Equal(deps["delta"], []string{"user"}) || len(deps) != 1 {
				t.Fatalf("RouteDependencies = %v, %v，期望 delta 依赖 user", deps, err)
			}

			rest := slices.DeleteFunc(slices.Clone(c.tab), func(f string) bool { return f == c.unregister })
			owners, err = WebOwners(map[string]Manifest{"user": {WebPaths: c.host}, "delta": {WebPaths: rest}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := RouteDependencies(parents, owners); err == nil || !strings.Contains(err.Error(), c.unregister) {
				t.Fatalf("挂在 user 路由下、没登记的 %s：err = %v，期望报错", c.unregister, err)
			}
		})
	}
}

func TestRouteParentsRejectsStaleTree(t *testing.T) {
	t.Run("新增的路由文件不在路由树里", func(t *testing.T) {
		src, files := loadRoutes(t, "mixed")
		extra := RoutesDir + "_authed/users/$id/billing.tsx"
		src[extra] = ""
		if _, err := RouteParents(src, append(files, extra)); err == nil || !strings.Contains(err.Error(), "pnpm gen:routes") {
			t.Fatalf("err = %v，期望提示 pnpm gen:routes", err)
		}
	})
	t.Run("路由树引用的文件不存在", func(t *testing.T) {
		src, files := loadRoutes(t, "mixed")
		gone := RoutesDir + "_authed/users.$id.delta.tsx"
		delete(src, gone)
		files = slices.DeleteFunc(files, func(f string) bool { return f == gone })
		if _, err := RouteParents(src, files); err == nil || !strings.Contains(err.Error(), "pnpm gen:routes") {
			t.Fatalf("err = %v，期望提示 pnpm gen:routes", err)
		}
	})
	t.Run("只有 .lazy.tsx 的路由", func(t *testing.T) {
		src, files := loadRoutes(t, "flat")
		src[RouteTree] += "\nconst AuthedLazyRouteImport = createFileRoute('/lazy')()\n" +
			"const AuthedLazyRoute = AuthedLazyRouteImport.update({\n  getParentRoute: () => AuthedRoute,\n} as any)\n"
		if _, err := RouteParents(src, files); err == nil || !strings.Contains(err.Error(), ".lazy.tsx") {
			t.Fatalf("err = %v，期望说明不支持只有 .lazy.tsx 的路由", err)
		}
	})
	t.Run("忽略以 - 开头的目录", func(t *testing.T) {
		src, files := loadRoutes(t, "flat")
		if !slices.Contains(files, RoutesDir+"_authed/-components/helper.tsx") {
			t.Fatal("测试数据应包含 -components 下的文件")
		}
		if _, err := RouteParents(src, files); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("没有后台前端", func(t *testing.T) {
		parents, err := RouteParents(mapSource{}, []string{"internal/app/modules.go"})
		if err != nil || len(parents) != 0 {
			t.Fatalf("RouteParents = %v, %v", parents, err)
		}
	})
}

func TestCheckWebPathsExist(t *testing.T) {
	owners := map[string]string{"web/admin/src/features/users": "user", "web/admin/src/routes/_authed/users/$id.tsx": "user"}
	files := []string{"web/admin/src/features/users/detail.tsx", "web/admin/src/routes/_authed/users/$id.tsx"}
	if err := CheckWebPathsExist(owners, files); err != nil {
		t.Fatal(err)
	}
	renamed := []string{"web/admin/src/features/users/detail.tsx", "web/admin/src/routes/_authed/users.$id.tsx"}
	if err := CheckWebPathsExist(owners, renamed); err == nil || !strings.Contains(err.Error(), "users/$id.tsx") {
		t.Fatalf("登记的文件改名后 err = %v，期望报错", err)
	}
}
