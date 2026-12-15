package spectest

import (
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// 模块的操作和场景可以挂在子 tag 下：按模块选时要包括子 tag，不能漏掉。
func TestInModuleIncludesSubTags(t *testing.T) {
	var s map[string]any
	if err := yaml.Unmarshal([]byte(`
tags:
  - {name: billing, description: 总述}
  - {name: billing-purchase, parent: billing, description: "## 购买商品"}
  - {name: billingx, description: 别的模块}
paths:
  /billing/purchases/{channel}:
    post: {tags: [billing-purchase], parameters: [{name: channel, in: path, schema: {type: string}}]}
  /billing/membership:
    get: {tags: [billing], parameters: [{name: channel, in: query, schema: {type: string}}]}
  /x/{channel}:
    get: {tags: [billingx], parameters: [{name: channel, in: path, schema: {type: string}}]}
`), &s); err != nil {
		t.Fatal(err)
	}
	spec := Spec(s)
	if got := spec.Params(spec.InModule("billing"), "channel"); len(got) != 2 {
		t.Fatalf("billing 模块的 channel 参数 = %v, want 根 tag 和子 tag 下各一个", got)
	}
	if got := spec.ModuleDescription("billing"); !strings.Contains(got, "总述") || !strings.Contains(got, "## 购买商品") || strings.Contains(got, "别的模块") {
		t.Fatalf("ModuleDescription = %q", got)
	}
}
