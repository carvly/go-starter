// Package spectest 供测试核对接口文档（api/*.yaml）与代码登记的取值一致：代码里登记、会随接入增减的取值（支付渠道、
// 登录入口等），spec 里定义一次带 enum 的 schema，各字段引用它，由测试保证 enum 就是代码里的清单、字段没有只给示例。
package spectest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// Spec 是解析后的 OpenAPI 文档。
type Spec map[string]any

// Load 读仓库根目录下的 api/<name>。
func Load(t testing.TB, name string) Spec {
	t.Helper()
	s, ok := LoadIfExists(t, name)
	if !ok {
		t.Fatalf("api/%s 不存在", name)
	}
	return s
}

// LoadIfExists 同 Load，文件不存在时返回 false（如后台 spec 随 staff 模块删除）。
func LoadIfExists(t testing.TB, name string) (Spec, bool) {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	data, err := os.ReadFile(filepath.Join(filepath.Dir(file), "../../../api", name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}
	if err != nil {
		t.Fatal(err)
	}
	// 解码到 map[string]any 而不是 Spec：yaml 会把嵌套的对象也解成目标类型，类型断言就对不上了。
	var s map[string]any
	if err := yaml.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return s, true
}

// Ref 是 components.schemas 下名为 name 的 schema 的引用。
func Ref(name string) string { return "#/components/schemas/" + name }

// Schema 返回 components.schemas 下名为 name 的 schema；没有时测试失败。
func (s Spec) Schema(t testing.TB, name string) map[string]any {
	t.Helper()
	v := dig(s, "components", "schemas", name)
	if v == nil {
		t.Fatalf("spec 没有 components.schemas.%s", name)
	}
	return v
}

// Lookup 返回 components.schemas 下名为 name 的 schema；没有时返回 nil（可选的部分随模块删除时）。
func (s Spec) Lookup(name string) map[string]any {
	return dig(s, "components", "schemas", name)
}

// Enum 是 schema 的 enum 取值。
func Enum(schema map[string]any) []string {
	list, _ := schema["enum"].([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		v, _ := x.(string)
		out = append(out, v)
	}
	return out
}

// Field 是 spec 里的一个属性或参数。
type Field struct {
	Path   string
	Schema map[string]any // 参数的 schema 或属性本身；数组取 items
}

// Properties 返回名字满足 schemaMatch 的 schema（含内联的嵌套对象、allOf 等）里名为 names 之一的属性。
func (s Spec) Properties(schemaMatch func(string) bool, names ...string) []Field {
	var out []Field
	for name, schema := range dig(s, "components", "schemas") {
		if schemaMatch(name) {
			walkProps(schema, "components.schemas."+name, names, &out)
		}
	}
	return out
}

// Params 返回 opMatch 选中的操作里名为 names 之一的参数（解析 components.parameters 的引用）。
func (s Spec) Params(opMatch func(path string, op map[string]any) bool, names ...string) []Field {
	var out []Field
	params := dig(s, "components", "parameters")
	for path, item := range dig(s, "paths") {
		ops, _ := item.(map[string]any)
		for method, op := range ops {
			op, ok := op.(map[string]any)
			if !ok || !opMatch(path, op) {
				continue
			}
			list, _ := op["parameters"].([]any)
			for _, p := range list {
				p, _ := p.(map[string]any)
				if ref, ok := p["$ref"].(string); ok {
					p, _ = params[strings.TrimPrefix(ref, "#/components/parameters/")].(map[string]any)
				}
				if name, _ := p["name"].(string); slices.Contains(names, name) {
					schema, _ := p["schema"].(map[string]any)
					out = append(out, Field{Path: fmt.Sprintf("%s %s 的参数 %s", method, path, name), Schema: items(schema)})
				}
			}
		}
	}
	return out
}

// HasTag 选中带某个 tag 的操作。
func HasTag(tag string) func(string, map[string]any) bool {
	return func(_ string, op map[string]any) bool {
		tags, _ := op["tags"].([]any)
		return slices.Contains(tags, any(tag))
	}
}

// Lists 报告字段是否列出了取值：引用 ref，或者写了 enum 且取值都在 allowed 里（只接受其中一部分时）。
func Lists(f Field, ref string, allowed []string) bool {
	if f.Schema == nil {
		return false
	}
	if f.Schema["$ref"] == ref {
		return true
	}
	enum := Enum(f.Schema)
	return len(enum) > 0 && !slices.ContainsFunc(enum, func(v string) bool { return !slices.Contains(allowed, v) })
}

func walkProps(node any, path string, names []string, out *[]Field) {
	switch v := node.(type) {
	case map[string]any:
		if props, ok := v["properties"].(map[string]any); ok {
			for _, name := range names {
				if s, ok := props[name].(map[string]any); ok {
					*out = append(*out, Field{Path: path + ".properties." + name, Schema: items(s)})
				}
			}
		}
		for k, child := range v {
			walkProps(child, path+"."+k, names, out)
		}
	case []any:
		for i, child := range v {
			walkProps(child, fmt.Sprintf("%s[%d]", path, i), names, out)
		}
	}
}

func items(s map[string]any) map[string]any {
	if it, ok := s["items"].(map[string]any); ok {
		return it
	}
	return s
}

func dig(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		next, _ := m[k].(map[string]any)
		if next == nil {
			return nil
		}
		m = next
	}
	return m
}
