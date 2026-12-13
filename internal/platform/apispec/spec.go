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
	Route      string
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
		Tags     []struct {
			Name    string `yaml:"name"`
			Summary string `yaml:"summary"`
		} `yaml:"tags"`
		Paths map[string]map[string]yaml.Node `yaml:"paths"`
	}
	if err := yaml.Unmarshal(spec, &s); err != nil {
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
			tag := ""
			if len(op.Tags) > 0 {
				tag = op.Tags[0]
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
