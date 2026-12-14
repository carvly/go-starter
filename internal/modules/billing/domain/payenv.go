package domain

import "app.local/internal/kit/clientenv"

// PaymentEnv 是客户端调起支付的环境，由客户端自报的端、系统和网页容器推出（PaymentEnvOf）。客户端不声明支付场景：
// 每个我方发起支付的渠道按环境选自己的场景（Checkout.ResolveScene），一个环境在一个渠道里最多一个场景。
type PaymentEnv string

const (
	// EnvDesktopWeb 是电脑浏览器。
	EnvDesktopWeb PaymentEnv = "desktop_web"
	// EnvMobileWeb 是手机浏览器（微信外）。
	EnvMobileWeb PaymentEnv = "mobile_web"
	// EnvWeChatMobileWeb 是手机微信里打开的网页。
	EnvWeChatMobileWeb PaymentEnv = "wechat_mobile_web"
	// EnvWeChatDesktopWeb 是电脑版微信里打开的网页：PC 微信能否调起 JSAPI 官方没有写明，渠道按电脑网页处理。
	EnvWeChatDesktopWeb PaymentEnv = "wechat_desktop_web"
	// EnvMiniprogramWebView 是小程序 web-view 里的网页：不能在里面发起微信支付，要回小程序原生页面购买。
	EnvMiniprogramWebView PaymentEnv = "miniprogram_webview"
	// EnvAndroidApp、EnvHarmonyOSApp、EnvIOSApp 是各系统的 App。
	EnvAndroidApp   PaymentEnv = "android_app"
	EnvHarmonyOSApp PaymentEnv = "harmonyos_app"
	EnvIOSApp       PaymentEnv = "ios_app"
	// EnvMiniprogramIOS、EnvMiniprogramOther 是微信小程序在 iOS 上和在其它系统上（含开发者工具）。
	EnvMiniprogramIOS   PaymentEnv = "miniprogram_ios"
	EnvMiniprogramOther PaymentEnv = "miniprogram_other"
)

// PaymentEnvOf 推出客户端的支付环境。网页、小程序没报系统时返回 ErrClientOSRequired（小程序 web-view 里不付款，不要求）；
// 不认识的端返回空串，我方发起支付的渠道都不可用。
func PaymentEnvOf(c ClientContext) (PaymentEnv, error) {
	switch c.Platform {
	case clientenv.PlatformWeb:
		if c.Container == clientenv.ContainerWeChatMiniprogram {
			return EnvMiniprogramWebView, nil
		}
		inWeChat := c.Container == clientenv.ContainerWeChat
		switch {
		case clientenv.IsMobileOS(c.OS) && inWeChat:
			return EnvWeChatMobileWeb, nil
		case clientenv.IsMobileOS(c.OS):
			return EnvMobileWeb, nil
		case clientenv.IsDesktopOS(c.OS) && inWeChat:
			return EnvWeChatDesktopWeb, nil
		case clientenv.IsDesktopOS(c.OS):
			return EnvDesktopWeb, nil
		}
		return "", ErrClientOSRequired
	case clientenv.PlatformWeChatMiniprogram:
		switch c.OS {
		case "":
			return "", ErrClientOSRequired
		case clientenv.OSIOS:
			return EnvMiniprogramIOS, nil
		}
		return EnvMiniprogramOther, nil
	case clientenv.PlatformAndroid:
		return EnvAndroidApp, nil
	case clientenv.PlatformHarmonyOS:
		return EnvHarmonyOSApp, nil
	case clientenv.PlatformIOS:
		return EnvIOSApp, nil
	}
	return "", nil
}

// checkoutAllowed 报告这个环境能不能用我方发起的支付（Checkout）卖数字商品：iOS App 内必须用 Apple 支付（App Store 规则），
// 对所有我方发起支付的渠道都成立，所以由 domain 判断，不交给各渠道。iOS 上的浏览器、小程序是别的环境，不受影响。
func (e PaymentEnv) checkoutAllowed() bool { return e != EnvIOSApp }
