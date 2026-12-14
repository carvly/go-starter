// Package authn 是前台鉴权的错误契约：会话识别器（user 模块）和网关识别器（platform）返回同一组错误值，
// 放在两边都能依赖的 kit 里，只有一份定义。Code/Message 原样返回给客户端，客户端按 Code 处理令牌
// （见 docs/agents/http.md 的"客户端约定"）。
package authn

import "app.local/internal/kit/errs"

var (
	// ErrAuthenticationRequired：必须登录的操作没带令牌。客户端引导用户登录。
	ErrAuthenticationRequired = errs.New(errs.KindUnauthorized, "authentication_required", "请先登录")
	// ErrInvalidToken：带了令牌，但令牌无效、过期或会话已失效（没带令牌是 ErrAuthenticationRequired）。客户端清掉令牌
	// （Web 的 cookie 由服务端在这次响应里清除），GET 不带令牌重试一次，其余引导登录。
	ErrInvalidToken = errs.New(errs.KindUnauthorized, "invalid_token", "登录状态已失效，请重新登录")
	// ErrSessionReplaced：会话被新登录按登录策略顶掉。客户端提示后由用户确认再登录，不能自动重新登录，
	// 否则两台设备会互相顶下线。
	ErrSessionReplaced = errs.New(errs.KindUnauthorized, "session_replaced", "账号已在其它设备登录，请重新登录")
	// ErrReauthRequired：操作声明了最近验证门槛（spec 的 security 带 recent_auth，即 † 操作），最近验证已过期。
	ErrReauthRequired = errs.New(errs.KindForbidden, "recent_auth_required", "该操作需要最近验证过身份，请重新验证后再试")
	// ErrMembershipRequired：操作声明了会员门槛（spec 的 security 带 member），用户现在不是会员。客户端打开购买页，
	// 购买后重试；不刷新、不清令牌。
	ErrMembershipRequired = errs.New(errs.KindForbidden, "membership_required", "开通会员后可以使用")
	// ErrCrossSiteRequest：凭据来自会话 cookie 的写请求，Origin 不在 HTTP_SESSION_COOKIE_ORIGINS 里或来自别的站点。只会出现在
	// Web，是部署问题（前端 origin 没登记），客户端不清令牌、不引导登录。
	ErrCrossSiteRequest = errs.New(errs.KindForbidden, "cross_site_request", "请求来源不受信任")
	// ErrAuthUnavailable：服务端暂时无法确认登录状态（会话校验不可用、身份断言因服务端原因验不过）。不返回 401：
	// 客户端收到 401 会清令牌，服务端的问题不能把用户登出。
	ErrAuthUnavailable = errs.New(errs.KindUnavailable, "auth_unavailable", "登录状态校验暂时不可用，请稍后重试")
)
