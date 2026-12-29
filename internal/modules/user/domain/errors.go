package domain

import (
	"app.local/internal/kit/authn"
	"app.local/internal/kit/errs"
)

// message 原样显示在客户端（前台用户直接看），所以用中文；Code 供客户端分支处理。
var (
	ErrNotFound = errs.New(errs.KindNotFound, "user_not_found", "用户不存在")
	// ErrInvalidState 是动作的前置条件不满足（如已经停用的再停用）。
	ErrInvalidState = errs.New(errs.KindConflict, "user_invalid_state", "用户当前的状态不能执行这个操作，请刷新后重试")

	// 登录与会话。
	ErrAccountUnavailable = errs.New(errs.KindForbidden, "account_unavailable", "账号已被停用，请联系客服")
	ErrLoginFailed        = errs.New(errs.KindUnauthorized, "login_failed", "登录失败，请重试")
	// 前台鉴权的错误由会话中间件和网关身份中间件共同返回，定义在 kit/authn，这里引用同一个值。
	ErrInvalidToken    = authn.ErrInvalidToken
	ErrSessionReplaced = authn.ErrSessionReplaced
	ErrReauthRequired  = authn.ErrReauthRequired
	// ErrReturnToInvalid 只在 server 配置错误时才会出现，返回给客户端的是同一个文案。
	ErrReturnToInvalid = errs.New(errs.KindInvalid, "invalid_return_to", "登录跳转地址不合法")
	// ErrSignupSourceInvalid 是声明的注册来源格式不合法：客户端的编程错误，格式合法但服务端不认得的值不报错。
	ErrSignupSourceInvalid = errs.New(errs.KindInvalid, "signup_source_invalid",
		"注册来源格式不合法：小写字母开头，只含小写字母、数字和下划线，最长 64 个字符")

	ErrIdentityNotFound   = errs.New(errs.KindNotFound, "identity_not_found", "登录方式不存在")
	ErrSessionNotFound    = errs.New(errs.KindNotFound, "session_not_found", "会话不存在")
	ErrAlreadyBound       = errs.New(errs.KindConflict, "identity_bound", "该登录方式已绑定其它账号")
	ErrLastIdentity       = errs.New(errs.KindConflict, "last_identity", "不能解绑唯一的登录方式")
	ErrReauthWrongAccount = errs.New(errs.KindUnauthorized, "reauth_wrong_account", "重新验证失败：该登录方式不属于当前账号")
	ErrNothingToUpdate    = errs.New(errs.KindInvalid, "invalid_request", "没有要修改的字段")
	ErrDisplayNameEmpty   = errs.New(errs.KindInvalid, "display_name_empty", "昵称不能为空")
	// 上传头像。没有登记文件能力（服务没有启用上传）时返回 ErrAvatarUploadUnavailable。
	ErrAvatarFileInvalid       = errs.New(errs.KindInvalid, "avatar_file_invalid", "头像文件不可用，请重新上传")
	ErrAvatarUploadUnavailable = errs.New(errs.KindInvalid, "avatar_upload_unavailable", "暂不支持上传头像")
	ErrInvalidCursor           = errs.New(errs.KindInvalid, "invalid_cursor", "分页参数不合法，请从第一页重新加载")
	// ErrReauthMethodUnavailable 是账号有更强的凭据（手机号）时用第三方重新验证。
	ErrReauthMethodUnavailable = errs.New(errs.KindForbidden, "reauth_method_unavailable", "账号已绑定手机号，请用手机验证码重新验证")

	// 验证码。登录时码不对返回 ErrLoginFailed，已登录的绑定、重新验证返回 ErrOTPInvalid。
	ErrOTPInvalid         = errs.New(errs.KindInvalid, "otp_invalid", "验证码不正确或已失效，请重新输入或重新获取")
	ErrOTPSendLimited     = errs.New(errs.KindTooManyRequests, "otp_send_limited", "验证码发送太频繁，请稍后再试")
	ErrOTPSendFailed      = errs.New(errs.KindUnavailable, "otp_send_failed", "验证码发送失败，请稍后重试")
	ErrOTPUnavailable     = errs.New(errs.KindUnavailable, "otp_unavailable", "验证码暂时无法使用，请稍后重试或换其它方式登录")
	ErrOTPChannelInvalid  = errs.New(errs.KindInvalid, "otp_channel_invalid", "不支持的验证码发送方式")
	ErrPhoneInvalid       = errs.New(errs.KindInvalid, "phone_invalid", "手机号格式不正确，请带上国家码")
	ErrCaptchaInvalid     = errs.New(errs.KindInvalid, "captcha_invalid", "人机验证未通过，请重试")
	ErrCaptchaUnavailable = errs.New(errs.KindUnavailable, "captcha_unavailable", "人机验证暂时无法使用，请稍后重试")

	// ErrDeletionBlocked 是注销前还有没确认或不能确认的事项（DeletionBlockers），客户端取出事项展示给用户。
	ErrDeletionBlocked = errs.New(errs.KindConflict, "deletion_blocked", "注销前还有需要确认的事项")
)
