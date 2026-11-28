package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// httpclientDir 是出站 HTTP 的唯一出口：只有它可以直接用 net/http 的客户端。
const httpclientDir = "internal/platform/httpclient"

// forbiddenOutbound 是绕过 httpclient 的写法（导入路径 → 禁止引用的名字）。自己建客户端或用默认客户端会漏掉 httpclient
// 固定做的事：span 和指标只记低基数属性、错误不带 URL（查询串里有 secret）、应答体上限、不跟随重定向、不传播
// traceparent；otelhttp.NewTransport 会把完整 URL 记进 url.full。
var forbiddenOutbound = map[string][]string{
	"net/http": {"Client", "DefaultClient", "DefaultTransport", "Get", "Head", "Post", "PostForm"},
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp": {"NewTransport"},
}

type outboundRef struct {
	line int
	name string
}

// outboundRefs 是一个文件里对 forbiddenOutbound 的引用，按导入时用的名字识别（别名导入也算）。
func outboundRefs(t *testing.T, path string, src any) []outboundRef {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	local := map[string]string{} // 文件里的包名 → 导入路径
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		if _, ok := forbiddenOutbound[p]; !ok {
			continue
		}
		name := p[strings.LastIndex(p, "/")+1:]
		if p == "net/http" {
			name = "http"
		}
		if imp.Name != nil {
			name = imp.Name.Name
		}
		local[name] = p
	}
	var refs []outboundRef
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		x, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		p, ok := local[x.Name]
		if !ok {
			return true
		}
		for _, banned := range forbiddenOutbound[p] {
			if sel.Sel.Name == banned {
				refs = append(refs, outboundRef{line: fset.Position(sel.Pos()).Line, name: x.Name + "." + banned})
			}
		}
		return true
	})
	return refs
}

// 出站 HTTP 一律经 internal/platform/httpclient（docs/agents/http.md、observability.md）：运行时代码（internal、cmd）
// 不能自己建 http.Client、用默认客户端或 otelhttp.NewTransport。测试代码不受限（httptest、打桩）。
func TestOutboundHTTP_OnlyThroughHTTPClient(t *testing.T) {
	root := repoRoot()
	for _, dir := range []string{"internal", "cmd"} {
		walkGoFiles(t, filepath.Join(root, dir), func(path string) {
			rel, _ := filepath.Rel(root, path)
			if strings.HasSuffix(path, "_test.go") || strings.HasPrefix(filepath.ToSlash(rel), httpclientDir+"/") {
				return
			}
			for _, r := range outboundRefs(t, path, nil) {
				t.Errorf("%s:%d 用了 %s：出站 HTTP 一律经 internal/platform/httpclient（span 和指标只记低基数属性、"+
					"错误不带 URL、应答体上限、不跟随重定向）。改用 httpclient.New + Client.Do", rel, r.line, r.name)
			}
		})
	}
}

func TestOutboundRefs_FindsAliasedAndDefaultUses(t *testing.T) {
	src := `package p

import (
	nethttp "net/http"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

var c = &nethttp.Client{}
var t = otelhttp.NewTransport(nil)

func f() { _, _ = nethttp.Get("x"); _ = nethttp.StatusOK; _ = nethttp.MethodGet }
`
	refs := outboundRefs(t, "p.go", src)
	var got []string
	for _, r := range refs {
		got = append(got, r.name)
	}
	if strings.Join(got, ",") != "nethttp.Client,otelhttp.NewTransport,nethttp.Get" {
		t.Errorf("refs = %v", got)
	}
}
