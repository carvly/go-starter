package clientenv_test

import (
	"testing"

	"app.local/internal/kit/clientenv"
)

func TestResolveOS(t *testing.T) {
	for _, tc := range []struct{ platform, reported, want string }{
		{"android", "", "android"},
		{"ios", "", "ios"},
		{"harmonyos", "", "harmonyos"},
		{"ios", "android", "ios"}, // App 以端为准
		{"web", "macos", "macos"},
		{"web", "", ""},
		{"wechat-miniprogram", "ohos", "harmonyos"}, // 微信的原始取值，服务端转换
		{"wechat-miniprogram", "mac", "macos"},
		{"web", "ohos", "harmonyos"},
		{"web", "Windows", ""}, // 不在词表里
		{"wechat-miniprogram", "devtools", "devtools"},
		{"wechat-miniprogram", "iOS", ""},
	} {
		if got := clientenv.ResolveOS(tc.platform, tc.reported); got != tc.want {
			t.Errorf("ResolveOS(%q, %q) = %q, want %q", tc.platform, tc.reported, got, tc.want)
		}
	}
}

func TestContainer(t *testing.T) {
	const (
		safari  = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 Version/17.0 Mobile/15E148 Safari/604.1"
		wechat  = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148 MicroMessenger/8.0.50(0x18003237) NetType/WIFI Language/zh_CN"
		webview = wechat + " miniProgram/wx1234567890"
		pc      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/81.0 Safari/537.36 NetType/WIFI MicroMessenger/7.0.20.1781(0x6700143B) WindowsWechat(0x63090a13)"
	)
	for _, tc := range []struct{ platform, ua, want string }{
		{"web", safari, ""},
		{"web", wechat, clientenv.ContainerWeChat},
		{"web", pc, clientenv.ContainerWeChat},
		{"web", webview, clientenv.ContainerWeChatMiniprogram},
		{"wechat-miniprogram", wechat, ""}, // 只对网页端有值
		{"android", wechat, ""},
	} {
		if got := clientenv.Container(tc.platform, tc.ua); got != tc.want {
			t.Errorf("Container(%q, %q) = %q, want %q", tc.platform, tc.ua, got, tc.want)
		}
	}
}
