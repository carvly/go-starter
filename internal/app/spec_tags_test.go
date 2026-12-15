package app

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"app.local/internal/platform/apispec"
)

// 模块 oapi/config.yaml 的 include-tags 决定 oapi-codegen 生成哪些操作，spec 的 tag 树（parent）决定文档分组和模块归属：
// 两者是同一事实的两份写法，必须一致，否则子 tag 下的操作不生成、不注册，或被两个模块重复生成。
func TestIncludeTags_MatchSpecTagTree(t *testing.T) {
	root := repoRoot(t)
	for _, side := range []struct{ api, spec string }{{"httpapi", "api/openapi.yaml"}, {"adminapi", "api/admin.yaml"}} {
		spec, err := os.ReadFile(filepath.Join(root, side.spec))
		if err != nil {
			t.Fatal(err)
		}
		configs := map[string][]string{}
		for _, module := range moduleDirs(t) {
			path := filepath.Join(root, "internal", "modules", module, side.api, "oapi", "config.yaml")
			data, err := os.ReadFile(path)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			var config struct {
				OutputOptions struct {
					IncludeTags []string `yaml:"include-tags"`
				} `yaml:"output-options"`
			}
			if err := yaml.Unmarshal(data, &config); err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			configs[module] = config.OutputOptions.IncludeTags
		}
		problems, err := includeTagProblems(spec, configs)
		if err != nil {
			t.Fatalf("%s: %v", side.spec, err)
		}
		for _, p := range problems {
			t.Errorf("%s: %s（写法见 docs/agents/http.md 的\"子 tag\"）", side.spec, p)
		}
	}
}

func TestIncludeTagProblems_ReportsEachMistake(t *testing.T) {
	spec := []byte(`tags:
  - {name: catalog}
  - {name: catalog-reviews, parent: catalog}
  - {name: catalog-favorites, parent: catalog}
  - {name: user}
  - {name: billing}
`)
	problems, err := includeTagProblems(spec, map[string][]string{
		"catalog": {"catalog", "catalog-reviews"},
		"user":    {"user", "billing"},
		"orphan":  {"catalog-favorites"},
		"ghost":   {"nope"},
		"partial": {"user-x", "nope"},
		"billing": {"billing"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(problems, "\n")
	for _, want := range []string{
		"模块 catalog 的 include-tags 缺少 catalog-favorites",
		"模块 user 的 include-tags 有多个根 tag（billing、user）",
		"模块 orphan 的 include-tags 没有根 tag",
		"tag billing 同时属于模块 billing、user",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("没有报出 %q，实际：\n%s", want, got)
		}
	}
	if strings.Contains(got, "ghost") || strings.Contains(got, "partial") {
		t.Errorf("include-tags 都没在 spec 里声明的模块在这份 spec 里没有接口，不该报：\n%s", got)
	}
	// 删除 staff 会移除整个后台接入面：admin.yaml 里不再有其它模块的 tag，它们的 adminapi/oapi/config.yaml 仍在。
	ok, err := includeTagProblems(spec, map[string][]string{"catalog": {"catalog-reviews", "catalog", "catalog-favorites"}, "user": {"user"}, "staffless": {"users"}})
	if err != nil || len(ok) != 0 {
		t.Fatalf("一致的 include-tags 被误报：%v %v", ok, err)
	}
}

// includeTagProblems 检查每个模块的 include-tags 恰好是 spec 里一个根 tag 和它的全部子 tag，且各模块不重叠。apispec 要求
// 每个操作的 tag 都在顶层 tags 里声明，所以 include-tags 里没声明的 tag 不对应任何操作，不参与比较：include-tags 全都没
// 声明的模块在这份 spec 里没有接口（如删除 staff 后的后台）；spec 里有操作却没有模块生成，由 TestRoutes_MatchOpenAPISpec、
// TestAdminRoutes_MatchAdminSpec 报出。
func includeTagProblems(spec []byte, configs map[string][]string) ([]string, error) {
	tree, err := apispec.ModuleTags(spec)
	if err != nil {
		return nil, err
	}
	rootOf := map[string]string{}
	for root, tags := range tree {
		for _, tag := range tags {
			rootOf[tag] = root
		}
	}
	var problems []string
	owners := map[string][]string{}
	for _, module := range slices.Sorted(maps.Keys(configs)) {
		var tags, roots []string
		for _, tag := range configs[module] {
			root, ok := rootOf[tag]
			if !ok {
				continue
			}
			tags = append(tags, tag)
			owners[tag] = append(owners[tag], module)
			if root == tag {
				roots = append(roots, tag)
			}
		}
		if len(tags) == 0 {
			continue
		}
		slices.Sort(roots)
		switch len(roots) {
		case 0:
			problems = append(problems, fmt.Sprintf("模块 %s 的 include-tags 没有根 tag：要列出模块的根 tag 和它的全部子 tag", module))
			continue
		case 1:
		default:
			problems = append(problems, fmt.Sprintf("模块 %s 的 include-tags 有多个根 tag（%s）：一个模块只有一个根 tag，分组用子 tag", module, strings.Join(roots, "、")))
			continue
		}
		for _, tag := range tree[roots[0]] {
			if !slices.Contains(tags, tag) {
				problems = append(problems, fmt.Sprintf("模块 %s 的 include-tags 缺少 %s：子 tag 下的操作不会生成和注册", module, tag))
			}
		}
		for _, tag := range tags {
			if root := rootOf[tag]; root != roots[0] {
				problems = append(problems, fmt.Sprintf("模块 %s 的 include-tags 有 %s，它属于根 tag %s", module, tag, root))
			}
		}
	}
	for _, tag := range slices.Sorted(maps.Keys(owners)) {
		if modules := owners[tag]; len(modules) > 1 {
			slices.Sort(modules)
			problems = append(problems, fmt.Sprintf("tag %s 同时属于模块 %s", tag, strings.Join(modules, "、")))
		}
	}
	return problems, nil
}
