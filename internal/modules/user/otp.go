package user

import (
	"context"

	"app.local/internal/modules/user/domain"
	"app.local/internal/platform/sms/aliyun"
)

// CaptchaVerifier 是人机验证的扩展点类型，供组合根适配器接入人机验证供应商（规则见 domain.CaptchaVerifier）。
type CaptchaVerifier = domain.CaptchaVerifier

// SetCaptchaVerifier 在组合根完成模块构造后登记人机验证实现，用独立一行登记、不带条件。验证码由配置启用（USER_OTP_HMAC_KEY、
// USER_SMS_DAILY_BUDGET 和一个短信服务商，见 LoadConfig），发码前必须先通过人机验证：配置没启用时登记、nil、重复登记都
// panic；反过来配置启用了却没有登记，RegisterHTTP 时 panic，接口不能看似可用、调用时才失败。
func (m *Module) SetCaptchaVerifier(v CaptchaVerifier) {
	if v == nil {
		panic("user: SetCaptchaVerifier: verifier is required")
	}
	if m.captchaSet {
		panic("user: SetCaptchaVerifier: already called")
	}
	if m.smsSender == nil {
		panic("user: SetCaptchaVerifier: verification codes are disabled (USER_OTP_HMAC_KEY, USER_SMS_DAILY_BUDGET and ALIYUN_SMS_* are not set)")
	}
	m.Service.EnableOTP(domain.OTP{
		Sender:         m.smsSender,
		Captcha:        v,
		HMACKey:        []byte(m.cfg.OTPHMACKey),
		SMSDailyBudget: m.cfg.SMSDailyBudget,
	})
	m.captchaSet = true
}

// checkOTP 是配置和登记的交叉检查，在挂载前台接口时执行（只有 api 进程挂载，worker 不需要验证码）。
func (m *Module) checkOTP() {
	if m.smsSender != nil && !m.captchaSet {
		panic("user: verification codes are enabled but SetCaptchaVerifier was not called: register a CaptchaVerifier " +
			"with userM.SetCaptchaVerifier(...) in internal/app/modules.go, or unset USER_OTP_HMAC_KEY, USER_SMS_DAILY_BUDGET and ALIYUN_SMS_*")
	}
}

// configuredSMSSender 按配置装配短信服务商；验证码没启用时返回 nil。LoadConfig 已保证启用时有且只有配齐的服务商。
func configuredSMSSender(cfg Config, d Deps) domain.CodeSender {
	if !cfg.OTPEnabled() {
		return nil
	}
	c, err := aliyun.New(aliyun.Config{
		AccessKeyID: cfg.AliyunSMS.AccessKeyID, AccessKeySecret: cfg.AliyunSMS.AccessKeySecret,
		SignName: cfg.AliyunSMS.SignName, TemplateCode: cfg.AliyunSMS.TemplateCode, Endpoint: cfg.AliyunSMS.Endpoint,
		Metrics: d.HTTPClientMetrics,
	})
	if err != nil {
		panic("user: aliyun sms config passed LoadConfig but does not build a client: " + err.Error())
	}
	return aliyunSender{c}
}

// aliyunSender 把阿里云短信客户端适配成 domain.CodeSender：短信只带验证码，用途和有效期写在模板里。
type aliyunSender struct{ c *aliyun.Client }

func (s aliyunSender) SendCode(ctx context.Context, msg domain.CodeMessage) error {
	return s.c.SendVerificationCode(ctx, msg.Target, msg.Code)
}
