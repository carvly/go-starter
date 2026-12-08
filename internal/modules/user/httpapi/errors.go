package httpapi

import (
	"net/http"

	"github.com/labstack/echo/v5"

	"app.local/internal/kit/errs"
)

// 登录请求的客户端信息不完整（原生登录的 App 入口、验证码登录）。它们检查的是 HTTP 请求本身（请求头、请求体字段），
// 所以定义在接入层、文案写明要改哪里；返回时还没有使用授权码或验证码，客户端修正后可以直接重试。
var (
	errClientPlatformInvalid = errs.New(errs.KindInvalid, "client_platform_invalid",
		"App 登录必须带请求头 X-Client-Platform，取值 android、ios 或 harmonyos")
	errDeviceClassInvalid = errs.New(errs.KindInvalid, "device_class_invalid",
		"App 登录的请求体必须带 device_class，取值 phone 或 tablet")
	// errOTPClientPlatformInvalid 和 errClientPlatformInvalid 是同一个 code：验证码登录接受的端更多，文案不同。
	errOTPClientPlatformInvalid = errs.New(errs.KindInvalid, "client_platform_invalid",
		"验证码登录必须带请求头 X-Client-Platform，取值 web、android、ios、harmonyos 或 wechat-miniprogram")
	// errAvatarBothSet 是 PATCH /v1/me 同时带了外链头像和上传的头像。
	errAvatarBothSet = errs.New(errs.KindInvalid, "invalid_request", "avatar_url 和 avatar_file_id 不能同时传")
)

func errUnknownProvider(provider string) error {
	return echo.NewHTTPError(http.StatusBadRequest, "unknown provider: "+provider)
}
