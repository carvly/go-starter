package httpserver

import "testing"

func TestRedocCSP_ErrorsWhenSourcesCannotBeDerived(t *testing.T) {
	for name, in := range map[string][2]string{
		"Redoc 不是版本目录":   {"https://cdn.redoc.ly/redoc/latest.js", apiDocsScript},
		"脚本没有导入 Mermaid": {redocBundleURL, "console.log(1)"},
	} {
		if _, err := redocCSP(in[0], in[1]); err == nil {
			t.Errorf("%s：应返回错误，由 registerAPIDocs 在文档开启时报出，而不是包初始化时 panic", name)
		}
	}
}
