package user

import (
	"slices"
	"strings"
	"testing"

	"app.local/internal/modules/user/domain"
	"app.local/internal/platform/oauth"
	"app.local/internal/platform/spectest"
)

// 客户端只能从接口文档知道有哪些登录入口和登录方式：OAuthProvider、NativeProvider 的取值必须就是全部配置都齐时
// 登记的入口，每个 {provider} 路径参数都要引用它们；IdentityProvider 就是账号上会出现的登录方式。
func TestSpecListsProviders(t *testing.T) {
	cred := WeChatAppCredentials{AppID: "appid", Secret: "secret"}
	all := wechatRegistry(WeChatConfig{Web: cred, MP: cred, Mini: cred, App: cred}, oauth.WeChatOptions{})
	var browser, native, nonce []string
	for name, e := range all {
		switch {
		case e.Provider != nil:
			browser = append(browser, name)
		case e.Native != nil:
			native = append(native, name)
			if e.Native.Capabilities().Nonce {
				nonce = append(nonce, name)
			}
		}
	}
	identity := []string{domain.ProviderPhone, domain.ProviderWeChat}

	spec := spectest.Load(t, "openapi.yaml")
	sameSet(t, "openapi.yaml OAuthProvider", spectest.Enum(spec.Schema(t, "OAuthProvider")), browser)
	sameSet(t, "openapi.yaml NativeProvider", spectest.Enum(spec.Schema(t, "NativeProvider")), native)
	sameSet(t, "openapi.yaml IdentityProvider", spectest.Enum(spec.Schema(t, "IdentityProvider")), identity)
	// 后台的用户接口随 staff 模块删除，在的时候取值要一致。
	if admin, ok := spectest.LoadIfExists(t, "admin.yaml"); ok {
		if schema := admin.Lookup("IdentityProvider"); schema != nil {
			sameSet(t, "admin.yaml IdentityProvider", spectest.Enum(schema), identity)
		}
	}

	var nonceOp map[string]any
	fields := spec.Params(func(path string, op map[string]any) bool {
		if strings.HasSuffix(path, "/nonce") {
			nonceOp = op
			return false
		}
		return strings.Contains(path, "{provider}")
	}, "provider")
	if len(fields) == 0 {
		t.Fatal("api/openapi.yaml 里没有找到 {provider} 路径参数")
	}
	for _, f := range fields {
		ref, allowed := "OAuthProvider", browser
		if strings.Contains(f.Path, "/native/") {
			ref, allowed = "NativeProvider", native
		}
		if !spectest.Lists(f, spectest.Ref(ref), allowed) {
			t.Errorf("api/openapi.yaml 的 %s 没有列出取值：引用 %s", f.Path, ref)
		}
	}
	// nonce 接口只接受要求 nonce 的原生入口；一个都没有时 enum 写不出来，描述里要说明。
	if desc, _ := nonceOp["description"].(string); len(nonce) == 0 && !strings.Contains(desc, "目前没有需要 nonce 的 provider") {
		t.Error("没有要求 nonce 的原生入口：issueNativeNonce 的描述要写明\"目前没有需要 nonce 的 provider\"")
	}
	if len(nonce) > 0 {
		for _, f := range spec.Params(func(path string, _ map[string]any) bool { return strings.HasSuffix(path, "/nonce") }, "provider") {
			sameSet(t, f.Path, spectest.Enum(f.Schema), nonce)
		}
	}

	for _, f := range spec.Properties(func(name string) bool { return strings.Contains(name, "Identity") }, "provider") {
		if !spectest.Lists(f, spectest.Ref("IdentityProvider"), identity) {
			t.Errorf("api/openapi.yaml 的 %s 没有列出取值：引用 IdentityProvider", f.Path)
		}
	}
}

func sameSet(t *testing.T, what string, got, want []string) {
	t.Helper()
	got, want = slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))
	if !slices.Equal(got, want) {
		t.Errorf("%s 的取值是 %v，代码里登记的是 %v：增删时同步改 api/ 下的 spec", what, got, want)
	}
}
