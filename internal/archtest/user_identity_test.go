package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"app.local/tools/modinfo"
)

const httpserverPkg = "app.local/internal/platform/httpserver"

// httpserverRef 是文件里对 httpserver.<name> 的一次引用。
type httpserverRef struct {
	line int
	name string
}

// httpserverFile 是解析后的文件，以及它怎么引用 httpserver 包：qual 是限定名（import 的名字），unqualified 表示可以
// 不加限定直接用（点导入，或文件就在 httpserver 包里）。
type httpserverFile struct {
	fset        *token.FileSet
	f           *ast.File
	qual        string
	unqualified bool
	self        bool // 文件就在 httpserver 包里
}

func parseGo(t *testing.T, path string, src any) httpserverFile {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	hf := httpserverFile{fset: fset, f: f}
	if f.Name.Name == "httpserver" && strings.Contains(filepath.ToSlash(path), "internal/platform/httpserver/") {
		hf.unqualified, hf.self = true, true
	}
	for _, imp := range f.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p == httpserverPkg {
			switch {
			case imp.Name == nil:
				hf.qual = "httpserver"
			case imp.Name.Name == ".":
				hf.unqualified = true
			default:
				hf.qual = imp.Name.Name
			}
		}
	}
	return hf
}

// refName 报告 e（剥掉括号后）是不是对 httpserver.<name> 的引用，返回 name。
func (hf httpserverFile) refName(e ast.Expr) (string, bool) {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			break
		}
		e = p.X
	}
	switch x := e.(type) {
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok && hf.qual != "" && id.Name == hf.qual {
			return x.Sel.Name, true
		}
	case *ast.Ident:
		if hf.unqualified {
			return x.Name, true
		}
	}
	return "", false
}

// discardedOptionalErrors 是没有把 OptionalUserSessionFrom 的第三个返回值（错误）接住的位置：赋给 _、整个调用作为单独的
// 语句（含 go、defer）、或者不调用而取函数值（经变量或包装调用后无从检查）。丢弃它就是把带了无效令牌的已登录用户悄悄当成
// 匿名。
func discardedOptionalErrors(t *testing.T, path string, src any) []int {
	t.Helper()
	hf := parseGo(t, path, src)
	if hf.qual == "" && !hf.unqualified {
		return nil
	}
	const name = "OptionalUserSessionFrom"
	var lines []int
	add := func(n ast.Node) { lines = append(lines, hf.fset.Position(n.Pos()).Line) }
	isOptionalCall := func(e ast.Expr) bool {
		for {
			p, ok := e.(*ast.ParenExpr)
			if !ok {
				break
			}
			e = p.X
		}
		call, ok := e.(*ast.CallExpr)
		if !ok {
			return false
		}
		n, ok := hf.refName(call.Fun)
		return ok && n == name
	}
	blank := func(e ast.Expr) bool { id, ok := e.(*ast.Ident); return ok && id.Name == "_" }
	called := map[ast.Expr]bool{} // 作为被调用的函数出现的引用
	ast.Inspect(hf.f, func(n ast.Node) bool {
		switch s := n.(type) {
		case *ast.CallExpr:
			called[s.Fun] = true
			if p, ok := s.Fun.(*ast.ParenExpr); ok {
				called[p.X] = true
			}
		case *ast.FuncDecl:
			if hf.self && s.Recv == nil && s.Name.Name == name {
				return false // 定义本身
			}
		case *ast.AssignStmt:
			if len(s.Rhs) == 1 && isOptionalCall(s.Rhs[0]) && len(s.Lhs) == 3 && blank(s.Lhs[2]) {
				add(s)
			}
		case *ast.ValueSpec:
			if len(s.Values) == 1 && isOptionalCall(s.Values[0]) && len(s.Names) == 3 && s.Names[2].Name == "_" {
				add(s)
			}
		case *ast.ExprStmt:
			if isOptionalCall(s.X) {
				add(s)
			}
		case *ast.GoStmt:
			if isOptionalCall(s.Call) {
				add(s)
			}
		case *ast.DeferStmt:
			if isOptionalCall(s.Call) {
				add(s)
			}
		}
		return true
	})
	// 取函数值：引用出现在被调用以外的位置。
	ast.Inspect(hf.f, func(n ast.Node) bool {
		if fd, ok := n.(*ast.FuncDecl); ok && hf.self && fd.Recv == nil && fd.Name.Name == name {
			return false
		}
		e, ok := n.(ast.Expr)
		if !ok {
			return true
		}
		if sel, ok := e.(*ast.SelectorExpr); ok {
			if got, ok := hf.refName(sel); ok && got == name && !called[sel] {
				add(sel)
			}
			return false
		}
		if id, ok := e.(*ast.Ident); ok && hf.unqualified && id.Name == name && !called[id] {
			add(id)
		}
		return true
	})
	slices.Sort(lines)
	return slices.Compact(lines)
}

// 登录可选的 handler 必须原样返回 OptionalUserSessionFrom 的错误（docs/agents/auth.md 的"给操作加鉴权"）：带了令牌但
// 识别失败时降级成匿名，已登录用户会安静地拿到通用内容。errcheck 不查赋给 _ 的错误，这里补上。测试代码不受限。
func TestOptionalUserSession_ErrorNotDiscarded(t *testing.T) {
	root := repoRoot()
	for _, dir := range []string{"internal", "cmd"} {
		walkGoFiles(t, filepath.Join(root, dir), func(path string) {
			if strings.HasSuffix(path, "_test.go") {
				return
			}
			rel, _ := filepath.Rel(root, path)
			for _, line := range discardedOptionalErrors(t, path, nil) {
				t.Errorf("%s:%d 丢弃了 httpserver.OptionalUserSessionFrom 的错误：带了无效令牌的请求会被悄悄当成匿名。"+
					"改成 s, ok, err := httpserver.OptionalUserSessionFrom(c); if err != nil { return err }", rel, line)
			}
		})
	}
}

func TestDiscardedOptionalErrors_FindsEveryForm(t *testing.T) {
	src := `package p

import hs "app.local/internal/platform/httpserver"

func a(c any) {
	s, ok, _ := hs.OptionalUserSessionFrom(c)
	var x, y, _ = hs.OptionalUserSessionFrom(c)
	hs.OptionalUserSessionFrom(c)
	defer hs.OptionalUserSessionFrom(c)
	f := hs.OptionalUserSessionFrom
	u, v, _ := (hs.OptionalUserSessionFrom(c))
	_, _, err := hs.OptionalUserSessionFrom(c)
	if _, _, err := hs.OptionalUserSessionFrom(c); err != nil {
	}
	_, _, _, _, _, _, _ = s, ok, x, y, f, u, v
	_ = err
}
`
	if got := discardedOptionalErrors(t, "p.go", src); !slices.Equal(got, []int{6, 7, 8, 9, 10, 11}) {
		t.Errorf("lines = %v, want [6 7 8 9 10 11]", got)
	}
	dot := `package p

import . "app.local/internal/platform/httpserver"

func a(c any) { OptionalUserSessionFrom(c) }
`
	if got := discardedOptionalErrors(t, "p.go", dot); !slices.Equal(got, []int{5}) {
		t.Errorf("点导入 lines = %v, want [5]", got)
	}
}

// requireUserMiddlewares 是必须登录、† 操作的中间件：业务模块只能经 Deps 由组合根从提供前台登录的模块注入
// （user.Module.Middleware、RequireRecentAuth），在 modules.go 里显式依赖提供方，删除演练会连带处理。
var requireUserMiddlewares = []string{"NewRequireUser", "NewRequireRecentAuth"}

// httpserverRefs 是文件里对 httpserver.<names> 的引用（调用或取函数值都算，点导入也算）；httpserver 包自己不算。
func httpserverRefs(t *testing.T, path string, src any, names []string) []httpserverRef {
	t.Helper()
	hf := parseGo(t, path, src)
	if hf.self || (hf.qual == "" && !hf.unqualified) {
		return nil
	}
	var refs []httpserverRef
	ast.Inspect(hf.f, func(n ast.Node) bool {
		e, ok := n.(ast.Expr)
		if !ok {
			return true
		}
		_, isSel := e.(*ast.SelectorExpr)
		if name, ok := hf.refName(e); ok && slices.Contains(names, name) {
			refs = append(refs, httpserverRef{line: hf.fset.Position(e.Pos()).Line, name: name})
		}
		return !isSel
	})
	return refs
}

// 必须登录、† 操作的中间件只能由前台登录的提供方（tools/modinfo 的 UserAuthProvider）给出，其它代码——业务模块和组合根——
// 经提供方拿（userM.Middleware()、userM.RequireRecentAuth()）：直接调用时 modules.go 里看不出依赖提供方，删掉提供方后
// 它的必须登录操作一律 401，而不是随之删除。httpserver 包自己和测试代码不受限。
func TestRequireUserMiddlewares_OnlyFromProvider(t *testing.T) {
	root := repoRoot()
	src := modinfo.Dir(root)
	files, err := src.Files()
	if err != nil {
		t.Fatal(err)
	}
	provider, err := modinfo.UserAuthProvider(src, modinfo.List(files))
	if err != nil {
		t.Fatal(err)
	}
	providerDir := ""
	if provider != "" {
		providerDir = "internal/modules/" + provider + "/"
	}
	for _, dir := range []string{"internal", "cmd"} {
		walkGoFiles(t, filepath.Join(root, dir), func(path string) {
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if strings.HasSuffix(path, "_test.go") || (providerDir != "" && strings.HasPrefix(rel, providerDir)) {
				return
			}
			for _, r := range httpserverRefs(t, path, nil, requireUserMiddlewares) {
				t.Errorf("%s:%d 直接用了 httpserver.%s：只有提供前台登录的模块可以用，业务模块经 Deps 由组合根注入，组合根从提供方拿"+
					"（Auth: userM.Middleware()、RequireRecentAuth: userM.RequireRecentAuth()），见 docs/agents/auth.md 的\"给操作加鉴权\"", rel, r.line, r.name)
			}
		})
	}
}

func TestHTTPServerRefs_FindsCallsAndValues(t *testing.T) {
	src := `package p

import "app.local/internal/platform/httpserver"

var a = httpserver.NewRequireUser()
var b = httpserver.NewRequireRecentAuth
var c = httpserver.UserSessionFrom
`
	refs := httpserverRefs(t, "p.go", src, requireUserMiddlewares)
	if len(refs) != 2 || refs[0].name != "NewRequireUser" || refs[1].name != "NewRequireRecentAuth" {
		t.Errorf("refs = %+v", refs)
	}
	dot := `package p

import . "app.local/internal/platform/httpserver"

var a = NewRequireUser()
`
	if refs := httpserverRefs(t, "p.go", dot, requireUserMiddlewares); len(refs) != 1 {
		t.Errorf("点导入 refs = %+v", refs)
	}
}
