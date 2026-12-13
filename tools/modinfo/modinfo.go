// Package modinfo 从代码和 module.yaml 推导模块信息，供 tools/starter 与 tools/gen 共用。
// 能从代码推导的事实（谁提供后台鉴权、谁提供前台登录）直接解析 Go 源码，不另写声明。internal/archtest 也导入它
// （所以不放在 tools/internal 下）。
package modinfo

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Source 读取仓库文件（工作区或某个 git 版本）。
type Source interface {
	Read(name string) (string, error)
	Files() ([]string, error)
}

// ModulesGo 是组合根里模块清单所在的文件。
const ModulesGo = "internal/app/modules.go"

// List 是 internal/modules/<m>/module.go 存在的模块名，已排序。
func List(files []string) []string {
	var out []string
	for _, name := range files {
		parts := strings.Split(name, "/")
		if len(parts) == 4 && parts[0] == "internal" && parts[1] == "modules" && parts[3] == "module.go" {
			out = append(out, parts[2])
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Manifest 是 internal/modules/<m>/module.yaml：模块拥有的、无法从 Go 代码推导的文件。
type Manifest struct {
	WebPaths []string `yaml:"web_paths"`
}

// ReadManifest 读取并校验模块的 module.yaml。
func ReadManifest(src Source, module string) (Manifest, error) {
	data, err := src.Read("internal/modules/" + module + "/module.yaml")
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := yaml.Unmarshal([]byte(data), &m); err != nil {
		return Manifest{}, fmt.Errorf("%s/module.yaml: %w", module, err)
	}
	for _, p := range m.WebPaths {
		if pathpkg.Clean(p) != p || !strings.HasPrefix(p, "web/admin/") {
			return Manifest{}, fmt.Errorf("%s/module.yaml: invalid web path %q", module, p)
		}
	}
	return m, nil
}

// AdminAuthProviders 是 modules.go 的 adminAuth() 里引用到的模块：删掉它们，后台接入面整体去掉。
func AdminAuthProviders(modulesGo string) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), ModulesGo, modulesGo, 0)
	if err != nil {
		return nil, err
	}
	fields := moduleFields(f)
	var out []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || fn.Name.Name != "adminAuth" || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			// m.<Field>.X()：取 <Field>
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			inner, ok := sel.X.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if module, ok := fields[inner.Sel.Name]; ok && !slices.Contains(out, module) {
				out = append(out, module)
			}
			return true
		})
	}
	slices.Sort(out)
	return out, nil
}

// moduleFields 是 Modules 结构体的字段名到模块包名的映射（Staff *staff.Module → staff）。
func moduleFields(f *ast.File) map[string]string {
	out := map[string]string{}
	ast.Inspect(f, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok || ts.Name.Name != "Modules" {
			return true
		}
		st, ok := ts.Type.(*ast.StructType)
		if !ok {
			return false
		}
		for _, field := range st.Fields.List {
			star, ok := field.Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			sel, ok := star.X.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Module" {
				continue
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok {
				continue
			}
			for _, name := range field.Names {
				out[name.Name] = pkg.Name
			}
		}
		return false
	})
	return out
}

// UserAuthProvider 是提供前台登录的模块：module.go 里有 func (m *Module) Middleware() echo.MiddlewareFunc（必须登录的
// 操作挂的中间件），并且同一个模块也有 func (m *Module) Identifier() httpserver.UserIdentifier（前台 server 的用户
// 识别器，见 docs/agents/auth.md）。没有时返回空串；多于一个、或只提供了其中一个时报错。生成器的 REPO-AUTH-MISSING 和
// internal/archtest 都经它判断，"谁是前台登录提供方"只有这一份定义。
func UserAuthProvider(src Source, modules []string) (string, error) {
	var found []string
	for _, module := range modules {
		data, err := src.Read("internal/modules/" + module + "/module.go")
		if err != nil {
			return "", err
		}
		f, err := parser.ParseFile(token.NewFileSet(), module+"/module.go", data, 0)
		if err != nil {
			return "", err
		}
		mw, id := hasModuleMethod(f, "Middleware", "MiddlewareFunc"), hasModuleMethod(f, "Identifier", "UserIdentifier")
		switch {
		case mw && id:
			found = append(found, module)
		case mw:
			return "", fmt.Errorf("模块 %s 提供了 Middleware()，却没有 Identifier() httpserver.UserIdentifier：前台 server 识别不了用户", module)
		case id:
			return "", fmt.Errorf("模块 %s 提供了 Identifier()，却没有 Middleware() echo.MiddlewareFunc：其它模块拿不到必须登录的中间件", module)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf("多个模块提供前台登录（Middleware() 和 Identifier()）：%s", strings.Join(found, ", "))
	}
}

// MembershipProvider 是提供会员的模块：module.go 里有 func (m *Module) Membership() httpserver.Membership（前台 server
// 用它检查 spec 里声明的 member，见 docs/agents/auth.md）。没有时返回空串，多于一个时报错。生成器的
// REPO-MEMBER-MISSING 和删除计划都经它判断。
func MembershipProvider(src Source, modules []string) (string, error) {
	var found []string
	for _, module := range modules {
		data, err := src.Read("internal/modules/" + module + "/module.go")
		if err != nil {
			return "", err
		}
		f, err := parser.ParseFile(token.NewFileSet(), module+"/module.go", data, 0)
		if err != nil {
			return "", err
		}
		if hasModuleMethod(f, "Membership", "Membership") {
			found = append(found, module)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf("多个模块提供会员（Membership()）：%s", strings.Join(found, ", "))
	}
}

// hasModuleMethod 报告 f 里有没有 func (m *Module) <name>() <pkg>.<result>。
func hasModuleMethod(f *ast.File, name, result string) bool {
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || fn.Name.Name != name || len(fn.Recv.List) != 1 {
			continue
		}
		star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		if id, ok := star.X.(*ast.Ident); !ok || id.Name != "Module" {
			continue
		}
		if fn.Type.Params.NumFields() != 0 || fn.Type.Results == nil || len(fn.Type.Results.List) != 1 {
			continue
		}
		if sel, ok := fn.Type.Results.List[0].Type.(*ast.SelectorExpr); ok && sel.Sel.Name == result {
			return true
		}
	}
	return false
}

// Dir 是工作区根目录，实现 Source：Files 只列出各模块的 module.go（List 和从代码推导提供方只需要它们）。
type Dir string

func (d Dir) Read(name string) (string, error) {
	data, err := os.ReadFile(filepath.Join(string(d), filepath.FromSlash(name)))
	return string(data), err
}

func (d Dir) Files() ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(string(d), "internal", "modules", "*", "module.go"))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		rel, err := filepath.Rel(string(d), m)
		if err != nil {
			return nil, err
		}
		out = append(out, filepath.ToSlash(rel))
	}
	return out, nil
}
