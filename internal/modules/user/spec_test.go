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

// 注册来源的契约写在 spec 里：格式和代码一致，所有能建号的登录入口都引用同一个 schema，登录响应必有 account_created，
// user tag 写明客户端的接入规则。
func TestSpecSignupSource(t *testing.T) {
	spec := spectest.Load(t, "openapi.yaml")
	if got := spec.Schema(t, "SignupSource")["pattern"]; got != domain.SignupSourcePattern {
		t.Errorf("SignupSource 的 pattern = %v, want %s", got, domain.SignupSourcePattern)
	}
	fields := append(spec.Properties(func(string) bool { return true }, "signup_source"),
		spec.Params(spectest.HasTag("user"), "signup_source")...)
	var entries []string
	for _, f := range fields {
		if f.Schema["$ref"] != spectest.Ref("SignupSource") {
			t.Errorf("%s 没有引用 SignupSource", f.Path)
		}
		entries = append(entries, f.Path)
	}
	if len(entries) != 3 {
		t.Errorf("声明注册来源的入口 = %v, want 原生登录、验证码登录的请求体和发起浏览器授权的参数", entries)
	}
	required, _ := spec.Schema(t, "SessionResponse")["required"].([]any)
	if !slices.Contains(required, any("account_created")) {
		t.Error("SessionResponse 必须把 account_created 列为必填：可选字段在生成的客户端里容易把\"没有\"当成 false")
	}
	var desc string
	for _, tag := range spec["tags"].([]any) {
		if tag := tag.(map[string]any); tag["name"] == "user" {
			desc, _ = tag["description"].(string)
		}
	}
	for _, rule := range []string{"## 注册来源与新用户", "之后补不回来", "不能先静默登录", "兑换接口不接收", "只在收到 `true` 时",
		"引导真正展示后才清除", "恰好一个响应是 `true`", "注销后用同一身份再登录", "只用于", "按 `direct` 记录"} {
		if !strings.Contains(desc, rule) {
			t.Errorf("user tag 的说明缺少客户端规则 %q", rule)
		}
	}
	if admin, ok := spectest.LoadIfExists(t, "admin.yaml"); ok {
		for _, f := range admin.Params(func(_ string, op map[string]any) bool { return op["operationId"] == "listUsers" }, "signup_source") {
			if f.Schema["pattern"] != domain.SignupSourcePattern {
				t.Errorf("admin.yaml %s 的 pattern = %v, want %s", f.Path, f.Schema["pattern"], domain.SignupSourcePattern)
			}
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
