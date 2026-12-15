package channel

import (
	"slices"
	"strings"
	"testing"

	"app.local/internal/platform/spectest"
)

// 客户端只能从接口文档知道有哪些渠道：BillingChannel 的取值必须就是已实现的，接口里每个渠道字段都要列出取值（引用它，
// 或者只接受部分渠道时写这部分的 enum），不能只给示例。支付场景由服务端按客户端环境选，不在前台接口里。
func TestSpecListsChannels(t *testing.T) {
	spec := spectest.Load(t, "openapi.yaml")
	billing := func(name string) bool { return strings.Contains(name, "Billing") }

	if got := spectest.Enum(spec.Schema(t, "BillingChannel")); !slices.Equal(got, Names()) {
		t.Errorf("BillingChannel 的 enum 是 %v，已实现的渠道是 %v：接入或删除渠道时同步改 api/openapi.yaml", got, Names())
	}
	params := spec.Params(spec.InModule("billing"), "channel", "channels")
	if len(params) == 0 {
		t.Error("billing 模块的操作里没有找到 channel 参数：检查是否按模块（根 tag 和子 tag）选操作")
	}
	fields := append(spec.Properties(billing, "channel", "channels"), params...)
	for _, f := range fields {
		if !spectest.Lists(f, spectest.Ref("BillingChannel"), Names()) {
			t.Errorf("api/openapi.yaml 的 %s 没有列出渠道取值：引用 BillingChannel，或写已实现渠道的 enum", f.Path)
		}
	}
}
