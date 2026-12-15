package httpserver_test

import (
	"crypto/sha256"
	"encoding/base64"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
)

var srcdocRe = regexp.MustCompile(`<iframe srcdoc="([^"]*)"`)

var mermaidImportRe = regexp.MustCompile(`https://cdn\.jsdelivr\.net/npm/mermaid@([^/'"]+)/`)

// assertDocsPage 检查 /docs 页面和它的 CSP：标题是 title、指向 specURL，Redoc 和 Mermaid 都锁定精确版本，iframe srcdoc 里的
// 内联脚本还原后逐字节等于 assets/api-docs.js，script-src 恰好是两个版本目录加内联脚本的哈希。
func assertDocsPage(t *testing.T, rec *httptest.ResponseRecorder, specURL, title string) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("/docs status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<title>"+title+"</title>") {
		t.Errorf("/docs 的页面标题应是 %q（前后台的文档同时打开时靠它区分），实际内容: %.300s", title, body)
	}
	if !strings.Contains(body, `spec-url="`+specURL+`"`) {
		t.Errorf("/docs 没有指向 %s，实际内容: %.300s", specURL, body)
	}
	if !strings.Contains(body, `src="https://cdn.redoc.ly/redoc/v3.4.1/bundles/redoc.standalone.js"`) {
		t.Errorf("/docs 没有引用锁定版本的 redoc bundle，实际内容: %.300s", body)
	}
	if !strings.Contains(body, `disable-telemetry="true"`) {
		t.Error(`/docs 缺少 disable-telemetry="true"：redoc v3 默认向 Redocly 上报匿名使用数据，且裸写属性（空字符串值）不会被当作 true，必须显式 ="true"`)
	}

	if !strings.Contains(body, "body{margin:0}") || !strings.Contains(body, "html:has(.redoc.dark){background:") {
		t.Error("/docs 应去掉 body 的默认外边距、暗色时给 html 涂底色：Redoc 只给 div.redoc 涂背景，否则暗色下四周露出白边")
	}

	file, err := os.ReadFile("assets/api-docs.js")
	if err != nil {
		t.Fatal(err)
	}
	script := string(file)
	if strings.Contains(strings.ToLower(script), "</script") {
		t.Fatal("assets/api-docs.js 含有 </script，内联后会提前结束脚本")
	}
	m := srcdocRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("/docs 应把脚本放进 iframe 的 srcdoc：Mermaid 在页面文档里量文字尺寸会让 Redoc 正文整体重算样式")
	}
	frame := html.UnescapeString(m[1])
	inline, ok := strings.CutPrefix(frame, `<!DOCTYPE html><script type="module">`)
	inline, closed := strings.CutSuffix(inline, "</script>")
	if !ok || !closed || inline != script {
		t.Fatalf("/docs iframe srcdoc 里的脚本应逐字节等于 assets/api-docs.js（CSP 哈希按原文计算），实际 %.200q", frame)
	}
	versions := mermaidImportRe.FindAllStringSubmatch(script, -1)
	if len(versions) != 1 || !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(versions[0][1]) {
		t.Fatalf("api-docs.js 应只从一个精确版本（如 mermaid@12.4.1）导入 Mermaid，实际 %v", versions)
	}

	sum := sha256.Sum256(file)
	wantScriptSrc := "script-src https://cdn.redoc.ly/redoc/v3.4.1/ https://cdn.jsdelivr.net/npm/mermaid@" + versions[0][1] +
		"/ 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	csp := rec.Header().Get(echo.HeaderContentSecurityPolicy)
	var scriptSrc string
	for directive := range strings.SplitSeq(csp, ";") {
		directive = strings.TrimSpace(directive)
		if strings.HasPrefix(directive, "script-src ") {
			scriptSrc = directive
		}
		if strings.Contains(directive, "'unsafe-eval'") || strings.Contains(directive, "*") ||
			(strings.Contains(directive, "'unsafe-inline'") && !strings.HasPrefix(directive, "style-src ")) {
			t.Errorf("CSP 指令 %q 放宽过头：不允许 'unsafe-eval'、通配来源，'unsafe-inline' 只允许出现在 style-src", directive)
		}
	}
	if scriptSrc != wantScriptSrc {
		t.Errorf("CSP 的 script-src = %q\nwant %q\n（只放行 Redoc、Mermaid 的锁定版本目录和内联脚本的哈希，不放行整个 CDN 域名）", scriptSrc, wantScriptSrc)
	}
}
