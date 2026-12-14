package httpapi

import (
	"net/http"

	"github.com/labstack/echo/v5"

	"app.local/internal/modules/user/domain"
	"app.local/internal/modules/user/httpapi/oapi"
	"app.local/internal/platform/httpserver"
)

// SendLoginOTP 发送登录验证码。
func (h *Handler) SendLoginOTP(c *echo.Context) error {
	var body oapi.SendLoginOTPRequest
	if err := c.Bind(&body); err != nil {
		return err
	}
	if err := c.Validate(&body); err != nil {
		return err
	}
	sent, err := h.service.SendLoginCode(c.Request().Context(), string(body.Channel), body.Target, body.CaptchaToken, c.RealIP())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toOTPSendResponse(sent))
}

// LoginOTP 是验证码登录。客户端信息在消费验证码之前检查：不合法时码还没用掉，客户端修正后可以用同一个码重试。
func (h *Handler) LoginOTP(c *echo.Context, params oapi.LoginOTPParams) error {
	var body oapi.OTPLoginRequest
	if err := c.Bind(&body); err != nil {
		return err
	}
	if err := c.Validate(&body); err != nil {
		return err
	}
	var deviceClass *string
	if body.DeviceClass != nil {
		deviceClass = new(string(*body.DeviceClass))
	}
	lc, err := otpLoginClient(c, params, deviceClass, deref(body.DeviceName))
	if err != nil {
		return err
	}
	lc.SignupSource = deref(body.SignupSource)
	tokens, err := h.service.LoginWithCode(c.Request().Context(), lc, string(body.Channel), body.Target, body.Code)
	if err != nil {
		return err
	}
	return h.respondWithSession(c, tokens)
}

// otpLoginClient 按 X-Client-Platform 决定会话的客户端：验证码登录不像第三方入口那样由 AppID 决定端，只能取客户端
// 自报的值，只用于展示和会话策略。App 和原生登录的 App 入口一样要求 device_class。
func otpLoginClient(c *echo.Context, params oapi.LoginOTPParams, deviceClass *string, deviceName string) (domain.LoginClient, error) {
	info := httpserver.ClientInfo{
		Platform: deref(params.XClientPlatform), OS: deref(params.XClientOS), Version: deref(params.XClientVersion),
	}.Sanitized()
	lc := domain.LoginClient{
		Client: info.Platform, ClientVersion: info.Version, ClientOS: info.OS, DeviceName: deviceName,
		IP: c.RealIP(), UserAgent: c.Request().UserAgent(),
	}
	switch {
	case info.Platform == domain.ClientWeb, info.Platform == domain.ClientWeChatMiniprogram:
	case domain.IsAppClient(info.Platform):
		if deviceClass == nil {
			return domain.LoginClient{}, errDeviceClassInvalid
		}
		lc.DeviceClass = *deviceClass
	default:
		return domain.LoginClient{}, errOTPClientPlatformInvalid
	}
	return lc, nil
}

// SendBindOTP 向要绑定的新号码发送验证码（†）。
func (h *Handler) SendBindOTP(c *echo.Context) error {
	var body oapi.SendBindOTPRequest
	if err := c.Bind(&body); err != nil {
		return err
	}
	if err := c.Validate(&body); err != nil {
		return err
	}
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	sent, err := h.service.SendBindCode(c.Request().Context(), s.UserID, string(body.Channel), body.Target, body.CaptchaToken, c.RealIP())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toOTPSendResponse(sent))
}

// BindPhone 用绑定验证码绑定或换绑手机号（†）。
func (h *Handler) BindPhone(c *echo.Context) error {
	var body oapi.BindPhoneRequest
	if err := c.Bind(&body); err != nil {
		return err
	}
	if err := c.Validate(&body); err != nil {
		return err
	}
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	bound, err := h.service.BindWithCode(c.Request().Context(), s.SessionID, s.UserID, domain.OTPChannelSMS, body.Target, body.Code)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toIdentity(bound))
}

// SendReauthOTP 向当前账号已绑定的手机号发送重新验证的验证码。
func (h *Handler) SendReauthOTP(c *echo.Context) error {
	var body oapi.SendReauthOTPRequest
	if err := c.Bind(&body); err != nil {
		return err
	}
	if err := c.Validate(&body); err != nil {
		return err
	}
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	sent, err := h.service.SendReauthCode(c.Request().Context(), s.UserID, body.CaptchaToken, c.RealIP())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toOTPSendResponse(sent))
}

// ReauthenticateOTP 用手机验证码重新验证，成功后更新会话的 auth_time。
func (h *Handler) ReauthenticateOTP(c *echo.Context) error {
	var body oapi.ReauthenticateOTPRequest
	if err := c.Bind(&body); err != nil {
		return err
	}
	if err := c.Validate(&body); err != nil {
		return err
	}
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	if err := h.service.ReauthenticateWithCode(c.Request().Context(), s.SessionID, s.UserID, body.Code); err != nil {
		return err
	}
	return c.NoContent(http.StatusNoContent)
}

func toOTPSendResponse(v *domain.CodeSent) oapi.OTPSendResponse {
	return oapi.OTPSendResponse{ExpiresIn: int64(v.ExpiresIn.Seconds()), ResendAfter: int64(v.ResendAfter.Seconds())}
}
