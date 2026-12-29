// Package httpapi 是 user 的前台 HTTP 适配器（微信登录、会话、账号）。
// handler 只做 Bind → Validate → 调 Service/编排 → 序列化；浏览器 OAuth 流程的
// 编排（state、绑定 cookie、跳转）在 flow.go。
package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	"app.local/internal/kit/authn"
	"app.local/internal/kit/secrand"
	"app.local/internal/modules/user/domain"
	"app.local/internal/modules/user/httpapi/oapi"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/oauth"
)

type Handler struct {
	service       *domain.Service
	oauth         oauth.Registry
	nativeClients map[string]string
	publicBaseURL string
	session       httpserver.SessionCookie
	cookies       cookieJar
}

type Deps struct {
	Service *domain.Service
	// OAuth 是路由 provider 到实现的注册表（module.go 用微信配置构造）。
	OAuth oauth.Registry
	// NativeClients 登记每个原生入口建立的会话属于哪个客户端：小程序、小游戏由入口（AppID）决定，值就是客户端；
	// 值为空表示 App 入口（同一个移动应用的多个系统共用），客户端取请求头 X-Client-Platform。
	NativeClients map[string]string
	// PublicBaseURL 是前台 API 的公开地址（HTTP_PUBLIC_BASE_URL），拼出浏览器登录的回调地址。
	PublicBaseURL string
	// SessionCookie 是前台会话 cookie（httpserver.SessionCookieFrom），登录按它交付令牌、登出按它清除；它不带 Secure 时
	// （明文 origin）绑定 cookie 也不带。
	SessionCookie httpserver.SessionCookie
}

func NewHandler(d Deps) *Handler {
	return &Handler{service: d.Service, oauth: d.OAuth, nativeClients: d.NativeClients, publicBaseURL: d.PublicBaseURL,
		session: d.SessionCookie, cookies: cookieJar{plainHTTP: !d.SessionCookie.Secure}}
}

// toExternalIdentity 把 oauth.Identity 转换成 domain 的中立类型。
func toExternalIdentity(v oauth.Identity) domain.ExternalIdentity {
	ext := domain.ExternalIdentity{
		Provider:  v.Provider,
		Subject:   v.Subject,
		Name:      v.Name,
		AvatarURL: v.AvatarURL,
	}
	if v.WeChat != nil {
		ext.WeChatAppID = v.WeChat.AppID
		ext.WeChatOpenID = v.WeChat.OpenID
	}
	return ext
}

func hashCookieValue(v string) string {
	return secrand.Hash(v)
}

// newBindingValue 生成浏览器绑定 cookie 的值（随机串，摘要入库）。
func newBindingValue() string {
	return secrand.URL(32)
}

func (h *Handler) redirectURI(provider string) string {
	return h.publicBaseURL + "/v1/auth/oauth/" + provider + "/callback"
}

// AuthorizeOAuth 发起浏览器登录授权：写一次性 state + 绑定 cookie，整页跳转到
// 第三方授权页。整页跳转不带 Origin 头，跳回的前端由查询参数 origin 声明，同样只接受登记的网页来源。
func (h *Handler) AuthorizeOAuth(c *echo.Context, provider oapi.OAuthProvider, params oapi.AuthorizeOAuthParams) error {
	entry, ok := h.oauth.Browser(string(provider))
	if !ok {
		return errUnknownProvider(string(provider))
	}
	u, err := h.authorizeURL(c, entry, domain.OAuthFlowRequest{
		Provider: string(provider), Intent: domain.IntentLogin, WebOrigin: params.Origin,
		ReturnTo: deref(params.ReturnTo), SignupSource: deref(params.SignupSource),
	})
	if err != nil {
		return err
	}
	return c.Redirect(http.StatusFound, u)
}

// OauthCallback 是第三方授权回调（GET），流程编排见 flow.go。
func (h *Handler) OauthCallback(c *echo.Context, provider oapi.OAuthProvider, _ oapi.OauthCallbackParams) error {
	return h.handleOAuthCallback(c, string(provider), c.QueryParams())
}

// OauthCallbackForm 是 response_mode=form_post 的回调（跨站表单 POST），和 GET 回调走同一个编排。
func (h *Handler) OauthCallbackForm(c *echo.Context, provider oapi.OAuthProvider) error {
	form, err := c.FormValues()
	if err != nil || form.Get("state") == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid callback form")
	}
	return h.handleOAuthCallback(c, string(provider), form)
}

// IssueNativeNonce 为要求 nonce 的原生 provider 签发一次性 nonce；其它 provider 返回 400，不白写一行。
func (h *Handler) IssueNativeNonce(c *echo.Context, provider string) error {
	entry, ok := h.oauth.NativeEntry(provider)
	if !ok {
		return errUnknownProvider(provider)
	}
	if !entry.Native.Capabilities().Nonce {
		return echo.NewHTTPError(http.StatusBadRequest, "provider does not use nonce: "+provider)
	}
	nonce, err := h.service.IssueNativeNonce(c.Request().Context(), provider)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, oapi.NativeNonceResponse{Nonce: nonce})
}

// ExchangeOAuth 是浏览器登录的最后一步：前端用回调带回的一次性兑换码发同站
// 请求，校验绑定 cookie 后完成登录并交付会话。
func (h *Handler) ExchangeOAuth(c *echo.Context, params oapi.ExchangeOAuthParams) error {
	var body oapi.ExchangeRequest
	if err := c.Bind(&body); err != nil {
		return err
	}
	if err := c.Validate(&body); err != nil {
		return err
	}
	ctx := c.Request().Context()

	st, err := h.service.TakeOAuthResult(ctx, body.Code)
	if err != nil {
		// 兑换码无效、已用过或已过期：和回调侧的 state 一样按 400 处理。
		return echo.NewHTTPError(http.StatusBadRequest, "invalid or expired exchange code")
	}
	if err := h.checkBindingCookie(c, domain.ExchangeCodePrefix(body.Code), st.BindingHash); err != nil {
		return err
	}
	// 兑换完成，清除绑定 cookie。
	h.cookies.clearBinding(c, domain.ExchangeCodePrefix(body.Code))
	if st.Identity == nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid exchange code")
	}

	// 浏览器流程依赖绑定 cookie，只有浏览器能走完，客户端固定为 web，不看 X-Client-Platform。
	client := httpserver.ClientInfo{Version: deref(params.XClientVersion)}.Sanitized()
	tokens, err := h.service.Login(ctx, domain.LoginClient{
		Client: domain.ClientWeb, ClientVersion: client.Version, IP: c.RealIP(), UserAgent: c.Request().UserAgent(),
		SignupSource: st.SignupSource,
	}, *st.Identity)
	if err != nil {
		return err
	}
	if tokens.ReturnTo == "" {
		tokens.ReturnTo = st.ReturnTo
	}
	return h.respondWithSession(c, tokens)
}

// NativeLogin 是小程序 wx.login / App SDK 授权后的服务端校验登录。客户端信息在校验凭证之前检查：
// verifyNative 会用掉一次性的授权码和 nonce，先检查才能让客户端修正后直接重试。
func (h *Handler) NativeLogin(c *echo.Context, provider oapi.NativeProvider, params oapi.NativeLoginParams) error {
	var body oapi.NativeLoginRequest
	if err := c.Bind(&body); err != nil {
		return err
	}
	if err := c.Validate(&body); err != nil {
		return err
	}
	lc, err := h.nativeLoginClient(c, string(provider), params, body)
	if err != nil {
		return err
	}
	ext, err := h.verifyNative(c, string(provider), nativeInput{Code: body.Code, IDToken: body.IdToken, Nonce: body.Nonce, Name: body.Name})
	if err != nil {
		return err
	}
	tokens, err := h.service.Login(c.Request().Context(), lc, ext)
	if err != nil {
		return err
	}
	return h.respondWithSession(c, tokens)
}

// nativeLoginClient 按入口的登记决定会话的客户端：小程序入口取登记的值，App 入口要求 X-Client-Platform 是
// android、ios、harmonyos，并且请求体带 device_class。系统按决定下来的客户端推出（App 由端决定，小程序取 X-Client-OS）；
// 其余客户端信息是自报的，格式不对就不记。声明的注册来源格式不对时拒绝（它会写进账号）。
func (h *Handler) nativeLoginClient(c *echo.Context, provider string, params oapi.NativeLoginParams, body oapi.NativeLoginRequest) (domain.LoginClient, error) {
	fixed, ok := h.nativeClients[provider]
	if _, enabled := h.oauth.NativeEntry(provider); !ok || !enabled {
		return domain.LoginClient{}, errUnknownProvider(provider)
	}
	platform := deref(params.XClientPlatform)
	if fixed != "" {
		platform = fixed
	}
	info := httpserver.ClientInfo{Platform: platform, OS: deref(params.XClientOS), Version: deref(params.XClientVersion)}.Sanitized()
	lc := domain.LoginClient{
		Client: fixed, ClientVersion: info.Version, ClientOS: info.OS, DeviceName: deref(body.DeviceName),
		IP: c.RealIP(), UserAgent: c.Request().UserAgent(), SignupSource: deref(body.SignupSource),
	}
	if err := domain.CheckSignupSource(lc.SignupSource); err != nil {
		return domain.LoginClient{}, err
	}
	if fixed != "" {
		return lc, nil
	}
	if !domain.IsAppClient(info.Platform) {
		return domain.LoginClient{}, errClientPlatformInvalid
	}
	if body.DeviceClass == nil {
		return domain.LoginClient{}, errDeviceClassInvalid
	}
	lc.Client, lc.DeviceClass = info.Platform, string(*body.DeviceClass)
	return lc, nil
}

// Logout 吊销本次请求凭据对应的会话。凭据经 httpserver.RequestCredential 取（cookie 凭据同样做 CSRF 检查，跨站请求不能
// 把用户强制登出）；不经 OptionalUserSessionFrom：登出要幂等，令牌失效也返回 204。凭据来自 Authorization 时不清 cookie：
// 吊销的不是 cookie 里的会话，清掉它只会让那个会话在服务端一直有效、没人能再登出。
func (h *Handler) Logout(c *echo.Context) error {
	cred, err := httpserver.RequestCredential(c)
	if errors.Is(err, authn.ErrCrossSiteRequest) {
		return err
	}
	if err == nil && cred.Source != httpserver.CredentialNone {
		if err := h.service.Logout(c.Request().Context(), sessionToken(cred)); err != nil {
			return err
		}
	}
	if h.session.Name != "" && cred.Source != httpserver.CredentialHeader {
		c.SetCookie(h.session.Clear())
	}
	return c.NoContent(http.StatusNoContent)
}

// UpdateMe 修改昵称和头像。
func (h *Handler) UpdateMe(c *echo.Context) error {
	var body oapi.UpdateMeRequest
	if err := c.Bind(&body); err != nil {
		return err
	}
	if body.DisplayName != nil {
		v := strings.TrimSpace(*body.DisplayName)
		body.DisplayName = &v
	}
	if err := c.Validate(&body); err != nil {
		return err
	}
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	if body.AvatarUrl != nil && body.AvatarFileId != nil {
		return errAvatarBothSet
	}
	var fileID *string
	if body.AvatarFileId != nil {
		v := strings.ToLower(*body.AvatarFileId)
		fileID = &v
	}
	user, err := h.service.UpdateMe(c.Request().Context(), s.UserID, body.DisplayName, body.AvatarUrl, fileID)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toUser(user))
}

func (h *Handler) GetMe(c *echo.Context) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	user, err := h.service.Get(c.Request().Context(), s.UserID)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toUser(user))
}

func (h *Handler) ListMyIdentities(c *echo.Context, params oapi.ListMyIdentitiesParams) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	idns, next, err := h.service.ListMyIdentities(c.Request().Context(), s.UserID, deref(params.Cursor), deref(params.Limit))
	if err != nil {
		return err
	}
	resp := oapi.IdentityList{Items: make([]oapi.Identity, 0, len(idns))}
	for _, v := range idns {
		resp.Items = append(resp.Items, toIdentity(v))
	}
	if next != "" {
		resp.NextCursor = &next
	}
	return c.JSON(http.StatusOK, resp)
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// BindIdentityOAuth 发起浏览器绑定：返回 authorize_url，回调里完成绑定。
func (h *Handler) BindIdentityOAuth(c *echo.Context, provider oapi.OAuthProvider) error {
	return h.startBoundFlow(c, string(provider), domain.IntentBind)
}

// BindIdentityNative 是原生 SDK 绑定，同步完成。
func (h *Handler) BindIdentityNative(c *echo.Context, provider oapi.NativeProvider) error {
	var body oapi.NativeBindRequest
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
	ext, err := h.verifyNative(c, string(provider), nativeInput{Code: body.Code, IDToken: body.IdToken, Nonce: body.Nonce})
	if err != nil {
		return err
	}
	bound, err := h.service.BindIdentity(c.Request().Context(), s.SessionID, ext)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toIdentity(bound))
}

// UnbindIdentity 解绑登录方式（†）。
func (h *Handler) UnbindIdentity(c *echo.Context, id oapi.ID) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	if err := h.service.UnbindIdentity(c.Request().Context(), s.UserID, id.String(), s.SessionID); err != nil {
		return err
	}
	return c.NoContent(http.StatusNoContent)
}

// ReauthenticateOAuth 发起浏览器重新验证：返回 authorize_url，回调里更新 auth_time。
func (h *Handler) ReauthenticateOAuth(c *echo.Context, provider oapi.OAuthProvider) error {
	return h.startBoundFlow(c, string(provider), domain.IntentReauth)
}

// ReauthenticateNative 是原生 SDK 重新验证：凭证必须属于当前账号。
func (h *Handler) ReauthenticateNative(c *echo.Context, provider oapi.NativeProvider) error {
	var body oapi.NativeBindRequest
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
	ext, err := h.verifyNative(c, string(provider), nativeInput{Code: body.Code, IDToken: body.IdToken, Nonce: body.Nonce})
	if err != nil {
		return err
	}
	if err := h.service.Reauthenticate(c.Request().Context(), s.SessionID, ext); err != nil {
		return err
	}
	return c.NoContent(http.StatusOK)
}

func (h *Handler) ListMySessions(c *echo.Context, params oapi.ListMySessionsParams) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	sessions, next, err := h.service.ListMySessions(c.Request().Context(), s.UserID, deref(params.Cursor), deref(params.Limit))
	if err != nil {
		return err
	}
	resp := oapi.SessionList{Items: make([]oapi.Session, 0, len(sessions))}
	for _, v := range sessions {
		resp.Items = append(resp.Items, toSession(v, v.ID == s.SessionID))
	}
	if next != "" {
		resp.NextCursor = &next
	}
	return c.JSON(http.StatusOK, resp)
}

// RevokeMySession 是当前账号踢下线自己的一个会话。
func (h *Handler) RevokeMySession(c *echo.Context, id oapi.ID) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	if err := h.service.RevokeMySession(c.Request().Context(), s.UserID, id.String()); err != nil {
		return err
	}
	if id.String() == s.SessionID {
		h.clearEndedCookieSession(c)
	}
	return c.NoContent(http.StatusNoContent)
}

// DeleteMe 注销账号（†）：注销前置检查通过后吊销全部会话、删除登录方式和 openid、发布 user_deleted。
func (h *Handler) DeleteMe(c *echo.Context, params oapi.DeleteMeParams) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	if err := h.service.DeleteMe(c.Request().Context(), s.UserID, deref(params.Acknowledged)); err != nil {
		return err
	}
	// 注销吊销了账号的全部会话，浏览器里的 cookie 无论是不是本次请求的凭据都已失效。
	if h.session.Name != "" {
		c.SetCookie(h.session.Clear())
	}
	return c.NoContent(http.StatusNoContent)
}

func (h *Handler) ListMyDeletionBlockers(c *echo.Context) error {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return err
	}
	bs, err := h.service.DeletionBlockers(c.Request().Context(), s.UserID)
	if err != nil {
		return err
	}
	items := make([]oapi.DeletionBlocker, len(bs))
	for i, b := range bs {
		items[i] = oapi.DeletionBlocker{Code: b.Code, Message: b.Message, Acknowledgeable: b.Acknowledgeable}
	}
	return c.JSON(http.StatusOK, oapi.DeletionBlockerList{Items: items})
}

// clearEndedCookieSession 在本次请求凭据对应的会话已经结束（踢掉当前会话）时清掉会话 cookie：httpOnly cookie
// 前端删不掉，和登出一样由这次响应清除。凭据来自 Authorization 时不清：cookie 里的会话不是这一个。
func (h *Handler) clearEndedCookieSession(c *echo.Context) {
	if cred, err := httpserver.RequestCredential(c); err == nil && cred.Source == httpserver.CredentialCookie && h.session.Name != "" {
		c.SetCookie(h.session.Clear())
	}
}

// checkBindingCookie 校验绑定 cookie：没有 cookie、或摘要和流程行里登记的不一致，
// 就是登录 CSRF（别人把自己的回调链接发给了受害者），拒绝。
func (h *Handler) checkBindingCookie(c *echo.Context, statePrefix8 string, want *string) error {
	v, ok := bindingCookieValue(c, statePrefix8)
	if !ok || want == nil || *want != hashCookieValue(v) {
		return echo.NewHTTPError(http.StatusBadRequest, "oauth flow not bound to this browser")
	}
	return nil
}

// respondWithSession 按请求来源交付会话令牌（见 internal/modules/user/docs/user.md 的"会话"）：Origin 在
// HTTP_SESSION_COOKIE_ORIGINS 里 → 只进 httpOnly cookie，响应体不含；否则放响应体，客户端存进系统安全存储。
func (h *Handler) respondWithSession(c *echo.Context, issued *domain.IssuedSession) error {
	resp := oapi.SessionResponse{Delivery: oapi.Body, ExpiresAt: issued.Session.ExpiresAt, AccountCreated: issued.AccountCreated}
	if issued.ReturnTo != "" {
		resp.ReturnTo = &issued.ReturnTo
	}
	if h.session.Name != "" && h.session.Delivers(c.Request().Header.Get(echo.HeaderOrigin)) {
		c.SetCookie(h.session.Cookie(issued.Token, issued.Session.ExpiresAt))
		resp.Delivery = oapi.Cookie
	} else {
		token := issued.Token
		resp.Token = &token
	}
	return c.JSON(http.StatusOK, resp)
}

func toUser(v *domain.User) oapi.User {
	return oapi.User{
		Id:          v.ID,
		DisplayName: v.DisplayName,
		AvatarUrl:   v.AvatarUrl,
		CreatedAt:   v.CreatedAt,
		UpdatedAt:   v.UpdatedAt,
	}
}

func toIdentity(v *domain.Identity) oapi.Identity {
	return oapi.Identity{
		Id:          v.ID,
		Provider:    oapi.IdentityProvider(v.Provider),
		Display:     v.Display(),
		LastLoginAt: v.LastLoginAt,
		CreatedAt:   v.CreatedAt,
	}
}

func toSession(v *domain.Session, current bool) oapi.Session {
	return oapi.Session{
		Id:            v.ID,
		Client:        oapi.SessionClient(v.Client),
		ClientVersion: optional(v.ClientVersion),
		ClientOs:      optional(v.ClientOS),
		DeviceClass:   optional(oapi.SessionDeviceClass(v.DeviceClass)),
		DeviceName:    v.DeviceName,
		Ip:            &v.IP,
		UserAgent:     &v.UserAgent,
		CreatedAt:     v.CreatedAt,
		LastUsedAt:    v.LastUsedAt,
		ExpiresAt:     v.ExpiresAt,
		Current:       current,
	}
}

// optional 把空值转成不返回的字段。
func optional[T ~string](v T) *T {
	if v == "" {
		return nil
	}
	return &v
}

var _ oapi.ServerInterface = (*Handler)(nil)
