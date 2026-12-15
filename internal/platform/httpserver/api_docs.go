package httpserver

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strings"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
)

// redocBundleURL 锁定 redoc 的具体版本，升级要显式改这里，
// 不跟 CDN 上的浮动 tag——与项目"版本固定"的惯例一致。
const redocBundleURL = "https://cdn.redoc.ly/redoc/v3.4.1/bundles/redoc.standalone.js"

// apiDocsScript 内联进 /docs 里一个隐藏 iframe 的 srcdoc，把 spec 描述里的 mermaid 代码块渲染成图（为什么放在 iframe 里
// 见脚本开头）。Mermaid 的版本只写在脚本的 import URL 里。内联而不是挂成静态文件：新增根路径要同步网关的精确匹配规则，
// 后台文档关闭时还会落到前端的 GET /*。
//
//go:embed assets/api-docs.js
var apiDocsScript string

// apiDocsFrameOpen 是 iframe 文档在脚本之前的部分。
const apiDocsFrameOpen = `<!DOCTYPE html><script type="module">`

var (
	redocDirRe   = regexp.MustCompile(`^https://cdn\.redoc\.ly/redoc/v[^/]+/`)
	mermaidDirRe = regexp.MustCompile(`https://cdn\.jsdelivr\.net/npm/mermaid@[^/'"]+/`)
)

// redocCSP 是 /docs 的 CSP，只用于这一条路由。脚本来源收窄到 Redoc 和 Mermaid 的锁定版本目录（以 / 结尾的来源按路径前缀匹配，
// 两者的分块都在目录下）：放行整个 CDN 域名等于给注入点留了加载任意脚本的通道。内联脚本用 sha256 放行，
// 不加 'unsafe-inline'。Redoc 运行时注入样式，style-src 仍要 'unsafe-inline'；connect-src 'self' 只够它
// fetch 同源的 spec（遥测已通过 disable-telemetry 关闭）。
// 推导不出来源目录时返回错误：文档开启时启动失败，关闭文档的部署不受影响。
func redocCSP(bundleURL, script string) (string, error) {
	redocDir := redocDirRe.FindString(bundleURL)
	mermaidDir := mermaidDirRe.FindString(script)
	if redocDir == "" || mermaidDir == "" {
		return "", fmt.Errorf("httpserver: cannot derive script source directories from %q and api-docs.js", bundleURL)
	}
	sum := sha256.Sum256([]byte(script))
	return "default-src 'self'; script-src " + redocDir + " " + mermaidDir +
		" 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'" +
		"; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'", nil
}

// redocPage 是 Redoc v3 的挂载页。disable-telemetry="true" 必须保留：v3 默认向
// Redocly 上报匿名使用数据（OpenTelemetry traces）。注意必须显式写 ="true"——
// redoc 用 String(v) === "true" 判断布尔选项，裸写属性（空字符串值）不生效。
// 页面用 strings.Replace 拼接。脚本 HTML 转义后放进 iframe 的 srcdoc：srcdoc 文档与页面同源、继承页面的 CSP，解析时
// 还原为原文，CSP 的哈希按原文计算仍对得上。iframe 要参与排版（Mermaid 在里面量文字尺寸），所以移到屏幕外而不是 display:none。
// Redoc 只给自己的根节点 div.redoc 涂背景（暗色是 --bg-color #22242b，变量定义在根节点上，html 读不到）：去掉 body 默认的
// 外边距，暗色时 html 用同一种底色，否则四周和回弹区域露出白色。
const redocPageTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{TITLE}}</title>
  <style>body{margin:0}html:has(.redoc.dark){background:#22242b;color-scheme:dark}</style>
</head>
<body>
  <redoc spec-url="{{SPEC_URL}}" disable-telemetry="true"></redoc>
  <script type="module" src="` + redocBundleURL + `"></script>
  <iframe srcdoc="{{FRAME}}" title="mermaid" aria-hidden="true" tabindex="-1"
    style="position:absolute;left:-10000px;top:0;width:1200px;height:800px;border:0;visibility:hidden"></iframe>
</body>
</html>
`

// registerAPIDocs 挂载 GET <specPath>（spec 原文）和 /docs（Redoc）；enabled 为 false 时
// 整组不注册。前台 server 挂 /openapi.yaml，后台 server 挂 /admin.yaml，各自只暴露自己的
// spec；title 是页面标题（浏览器标签页上的名字），前后台不同，同时打开时能区分。文档 UI 只有 Redoc 一个：曾经并存的 Swagger UI（echo-swagger）已移除——
// swaggo/files 上游最新版停在 v2.0.2（2024-12，捆绑 swagger-ui 5.18.2），而 swagger-ui
// 到 v5.32.0（2026-02）才官方支持 OpenAPI 3.2。
func registerAPIDocs(e *echo.Echo, enabled bool, specPath, title string, spec []byte) error {
	if !enabled {
		return nil
	}

	csp, err := redocCSP(redocBundleURL, apiDocsScript)
	if err != nil {
		return err
	}
	redocCSPMw, err := (middleware.SecureConfig{ContentSecurityPolicy: csp}).ToMiddleware()
	if err != nil {
		return err
	}

	e.GET(specPath, func(c *echo.Context) error {
		return c.Blob(http.StatusOK, "application/yaml", spec)
	})

	frame := html.EscapeString(apiDocsFrameOpen + apiDocsScript + "</script>")
	page := strings.NewReplacer("{{SPEC_URL}}", specPath, "{{TITLE}}", title, "{{FRAME}}", frame).Replace(redocPageTemplate)
	e.GET("/docs", func(c *echo.Context) error {
		return c.HTML(http.StatusOK, page)
	}, redocCSPMw)
	return nil
}
