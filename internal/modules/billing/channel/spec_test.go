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
	fields := append(spec.Properties(billing, "channel", "channels"), spec.Params(spectest.HasTag("billing"), "channel", "channels")...)
	for _, f := range fields {
		if !spectest.Lists(f, spectest.Ref("BillingChannel"), Names()) {
			t.Errorf("api/openapi.yaml 的 %s 没有列出渠道取值：引用 BillingChannel，或写已实现渠道的 enum", f.Path)
		}
	}
}
