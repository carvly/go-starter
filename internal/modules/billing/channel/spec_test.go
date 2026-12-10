package channel

import (
	"slices"
	"strings"
	"testing"

	"app.local/internal/platform/spectest"
)

// 客户端只能从接口文档知道有哪些渠道和支付场景：BillingChannel、BillingPaymentScene 的取值必须就是已实现的，
// 接口里每个渠道、支付场景字段都要列出取值（引用它们，或者只接受部分渠道时写这部分的 enum），不能只给示例。
func TestSpecListsChannelsAndScenes(t *testing.T) {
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

	var scenes []string
	for _, d := range Defs {
		for _, s := range d.Scenes() {
			if !slices.Contains(scenes, s) {
				scenes = append(scenes, s)
			}
		}
	}
	schema := spec.Schema(t, "BillingPaymentScene")
	if got := spectest.Enum(schema); !slices.Equal(got, scenes) {
		t.Errorf("BillingPaymentScene 的 enum 是 %v，渠道支持的场景是 %v（按 Defs 的顺序去重）", got, scenes)
	}
	// 同一个场景名在不同渠道里含义不同（如 app），描述按渠道逐行列出各自的场景。
	desc, _ := schema["description"].(string)
	for _, d := range Defs {
		if len(d.Scenes()) == 0 {
			continue
		}
		line := lineWithPrefix(desc, "- "+d.Name()+"：")
		for _, s := range d.Scenes() {
			if !strings.Contains(line, "`"+s+"`") {
				t.Errorf("BillingPaymentScene 的描述里，%s 那一行（\"- %s：\"开头）没有列出 `%s`", d.Name(), d.Name(), s)
			}
		}
	}
	for _, f := range spec.Properties(billing, "payment_scene") {
		if !spectest.Lists(f, spectest.Ref("BillingPaymentScene"), scenes) {
			t.Errorf("api/openapi.yaml 的 %s 没有列出支付场景取值：引用 BillingPaymentScene", f.Path)
		}
	}
}

func lineWithPrefix(text, prefix string) string {
	for line := range strings.Lines(text) {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}
