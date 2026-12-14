// Package clientenv 是客户端自报环境的统一词表：端（X-Client-Platform）、系统（X-Client-OS）和网页所在的容器。
// httpserver 按它解析请求，模块按它判断，名字只在这里定义。
package clientenv

import (
	"slices"
	"strings"
)

// 端（X-Client-Platform）里有特殊含义的取值。端的清单是开放的（以后的小程序、小游戏按 "<生态>-<形态>" 命名），这里只列
// 推导系统、容器要用到的。
const (
	PlatformWeb               = "web"
	PlatformAndroid           = "android"
	PlatformIOS               = "ios"
	PlatformHarmonyOS         = "harmonyos"
	PlatformWeChatMiniprogram = "wechat-miniprogram"
)

// 系统（X-Client-OS）的统一词表：系统名与端名一致，桌面系统用官方名，devtools 是小程序开发者工具。小程序原样上报微信
// wx.getDeviceInfo().platform，其中的 ohos、mac 由 ResolveOS 转成 harmonyos、macos。
const (
	OSIOS       = "ios"
	OSAndroid   = "android"
	OSHarmonyOS = "harmonyos"
	OSWindows   = "windows"
	OSMacOS     = "macos"
	OSLinux     = "linux"
	OSDevtools  = "devtools"
)

// OSes 是系统的全部取值，不在里面的按没报处理。
var OSes = []string{OSIOS, OSAndroid, OSHarmonyOS, OSWindows, OSMacOS, OSLinux, OSDevtools}

var (
	mobileOSes  = []string{OSIOS, OSAndroid, OSHarmonyOS}
	desktopOSes = []string{OSWindows, OSMacOS, OSLinux}
)

// IsMobileOS 报告 os 是不是手机、平板的系统。
func IsMobileOS(os string) bool { return slices.Contains(mobileOSes, os) }

// IsDesktopOS 报告 os 是不是电脑的系统。
func IsDesktopOS(os string) bool { return slices.Contains(desktopOSes, os) }

// appOS 是 App 的端对应的系统：App 不发 X-Client-OS，系统由端决定。
var appOS = map[string]string{PlatformAndroid: OSAndroid, PlatformIOS: OSIOS, PlatformHarmonyOS: OSHarmonyOS}

// osAliases 是客户端原样上报的宿主取值和统一词表的对应：微信 wx.getDeviceInfo().platform 的鸿蒙是 ohos、Mac 是 mac。
// 转换只在这里做，客户端不用转，日志、会话、条件里只出现统一词表的值。
var osAliases = map[string]string{"ohos": OSHarmonyOS, "mac": OSMacOS}

// ResolveOS 返回客户端的系统：App 由端决定（发了也以端为准），其它端取上报的值（宿主的原始取值按 osAliases 转换），
// 不在词表里的为空。
func ResolveOS(platform, reported string) string {
	if os, ok := appOS[platform]; ok {
		return os
	}
	if os, ok := osAliases[reported]; ok {
		return os
	}
	if slices.Contains(OSes, reported) {
		return reported
	}
	return ""
}

// 网页所在的容器：在某个 App 的内置浏览器里打开时有值，普通浏览器为空。
const (
	// ContainerWeChat 是微信内置浏览器。
	ContainerWeChat = "wechat"
	// ContainerWeChatMiniprogram 是小程序的 web-view。
	ContainerWeChatMiniprogram = "wechat-miniprogram"
)

// Container 从 User-Agent 识别网页所在的容器，只对网页端有值：微信内置浏览器带 MicroMessenger（微信支付官方按它分流
// JSAPI 和 H5），小程序 web-view 另带 miniProgram。
func Container(platform, userAgent string) string {
	if platform != PlatformWeb || !strings.Contains(userAgent, "MicroMessenger") {
		return ""
	}
	if strings.Contains(userAgent, "miniProgram") {
		return ContainerWeChatMiniprogram
	}
	return ContainerWeChat
}
