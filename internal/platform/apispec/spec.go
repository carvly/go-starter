// Package apispec 解析 api/openapi.yaml、api/admin.yaml 里与接入有关的声明：前台操作的门槛、后台操作的权限码。只依赖 yaml，
// 前后台 server（httpserver）、组合根和工具（tools/starter 的删除推导）共用同一套规则。
package apispec

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

const (
	// APIPrefix 是前台业务路由的前缀，与 api/openapi.yaml 的 servers.url 一致。
	APIPrefix = "/v1"
	// AdminAPIPrefix 是后台业务路由的前缀，与 api/admin.yaml 的 servers.url 一致。
	AdminAPIPrefix = "/admin/v1"
)

var specParamToEcho = strings.NewReplacer("{", ":", "}", "")

// SecurityRequirements 是 spec 的 security 字段：每一项是一种可选的鉴权方式（"或"），项内的方案名映射到角色列表。
type SecurityRequirements []map[string][]string

// operation 是 spec 里的一个操作。生成的注册代码不会把 operationId 带进请求上下文，所以前后台都按"请求方法 +
// 路由模板"建表。
type operation struct {
	Method string
	// Route 是 Echo 的路由模板，带前缀，如 /admin/v1/accounts/:id，与中间件里 c.Path() 的值一致。
	Route string
	// Tag 是操作所属模块的根 tag：操作挂在子 tag（带 parent 的 tag，只用于文档分组）下时取它的 parent。
	Tag        string
	Summary    string
	TagSummary string
	node       yaml.Node
}

// document 是前后台 spec 共用的解析结果：操作按路由模板、方法排序。
type document struct {
	// Security 是根级 security：没写 security 的操作继承它。
	Security SecurityRequirements
	Ops      []operation
}

func parse(spec []byte, prefix string) (document, error) {
	var s struct {
		Security SecurityRequirements `yaml:"security"`
		tagsSpec `yaml:",inline"`
		Paths    map[string]map[string]yaml.Node `yaml:"paths"`
	}
	if err := yaml.Unmarshal(spec, &s); err != nil {
		return document{}, err
	}
	roots, err := s.roots()
	if err != nil {
		return document{}, err
	}
	tagSummary := map[string]string{}
	for _, t := range s.Tags {
		tagSummary[t.Name] = t.Summary
	}
	doc := document{Security: s.Security}
	for path, items := range s.Paths {
		for method, node := range items {
			switch method {
			case "get", "post", "put", "patch", "delete":
			default:
				continue
			}
			var op struct {
				Tags    []string `yaml:"tags"`
				Summary string   `yaml:"summary"`
			}
			if err := node.Decode(&op); err != nil {
				return document{}, fmt.Errorf("%s %s: %w", method, path, err)
			}
			// 一个操作恰好挂一个在顶层 tags 里声明过的 tag：模块归属、文档分组和权限页分组都只认这一个，没声明的 tag
			// 不在 tag 树里，挂在它下面的操作会被当成一个独立模块。
			if len(op.Tags) != 1 {
				return document{}, fmt.Errorf("%s %s: 要恰好有一个 tag（模块的根 tag 或它的子 tag），现在是 %v", method, path, op.Tags)
			}
			tag, ok := roots[op.Tags[0]]
			if !ok {
				return document{}, fmt.Errorf("%s %s: tag %s 没有在顶层 tags 里声明", method, path, op.Tags[0])
			}
			doc.Ops = append(doc.Ops, operation{
				Method:     strings.ToUpper(method),
				Route:      prefix + specParamToEcho.Replace(path),
				Tag:        tag,
				Summary:    op.Summary,
				TagSummary: tagSummary[tag],
				node:       node,
			})
		}
	}
	slices.SortFunc(doc.Ops, func(a, b operation) int {
		return cmp.Or(cmp.Compare(a.Route, b.Route), cmp.Compare(a.Method, b.Method))
	})
	return doc, nil
}

// EffectiveSecurity 是一个操作生效的 security：操作上写了（包括 []）就用操作的，没写就继承根级的。node 是操作的
// YAML 节点。读 spec 的检查（如登录可选只用于 GET）也用它，与前台访问声明同一条规则。
func EffectiveSecurity(root SecurityRequirements, node yaml.Node) (SecurityRequirements, error) {
	var op struct {
		Security *SecurityRequirements `yaml:"security"`
	}
	if err := node.Decode(&op); err != nil {
		return nil, err
	}
	if op.Security != nil {
		return *op.Security, nil
	}
	return root, nil
}

// tagsSpec 是 spec 的顶层 tags。带 parent 的是子 tag（OpenAPI 3.2 的嵌套 tag），只用于在文档里给一个模块的操作分组；
// 模块仍由根 tag 表示。
type tagsSpec struct {
	Tags []struct {
		Name    string `yaml:"name"`
		Summary string `yaml:"summary"`
		Parent  string `yaml:"parent"`
	} `yaml:"tags"`
}

// roots 是每个声明的 tag 所属的根 tag（根 tag 是它自己）。子 tag 只有一层，name 以 "<parent>-" 开头。
func (s tagsSpec) roots() (map[string]string, error) {
	parent := map[string]string{}
	for _, t := range s.Tags {
		parent[t.Name] = t.Parent
	}
	roots := map[string]string{}
	for _, t := range s.Tags {
		if t.Parent == "" {
			roots[t.Name] = t.Name
			continue
		}
		grand, ok := parent[t.Parent]
		switch {
		case !ok:
			return nil, fmt.Errorf("tag %s 的 parent %s 没有声明", t.Name, t.Parent)
		case grand != "":
			return nil, fmt.Errorf("tag %s 的 parent %s 也是子 tag：子 tag 只有一层", t.Name, t.Parent)
		case !strings.HasPrefix(t.Name, t.Parent+"-"):
			return nil, fmt.Errorf("子 tag %s 的 name 要以 %s- 开头", t.Name, t.Parent)
		}
		roots[t.Name] = t.Parent
	}
	return roots, nil
}

// ModuleTags 是 spec 里每个根 tag（模块）的 tag 集合：根 tag 本身和它的全部子 tag。模块 oapi/config.yaml 的 include-tags
// 必须恰好是其中一项，oapi-codegen 才会生成这个模块的全部操作。
func ModuleTags(spec []byte) (map[string][]string, error) {
	var s tagsSpec
	if err := yaml.Unmarshal(spec, &s); err != nil {
		return nil, err
	}
	roots, err := s.roots()
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, t := range s.Tags {
		out[roots[t.Name]] = append(out[roots[t.Name]], t.Name)
	}
	for _, tags := range out {
		slices.Sort(tags)
	}
	return out, nil
}
