package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"app.local/internal/platform/httpclient"
)

// WeChatApp 是一个微信登录入口的应用凭据：网站应用、服务号、小程序、移动应用。
type WeChatApp struct {
	AppID  string
	Secret string
}

const defaultWeChatAPIBase = "https://api.weixin.qq.com"

// WeChatOptions 是微信登录入口共用的客户端选项。
type WeChatOptions struct {
	// APIBase 为空时用微信的正式地址，测试换成 httptest 服务器的地址。
	APIBase string
	// Metrics 是出站调用的指标（进程里一份，组合根构造），为 nil 时不记。
	Metrics *httpclient.Metrics
}

// wechatClient 是微信 API 的底层客户端，出站调用经 httpclient（client span 只记方法、域名、路径和状态码，错误不带 URL：
// 查询参数里有 appid、secret 和用户的 access_token）。
type wechatClient struct {
	http *httpclient.Client
}

func newWeChatClient(opts WeChatOptions) *wechatClient {
	if opts.APIBase == "" {
		opts.APIBase = defaultWeChatAPIBase
	}
	return &wechatClient{http: httpclient.MustNew(httpclient.Config{
		Service: "wechat", BaseURL: opts.APIBase, Timeout: 15 * time.Second, Metrics: opts.Metrics,
	})}
}

// wechatResponse 是带 errcode/errmsg 的返回体（内嵌 wechatError）。
type wechatResponse interface{ err() error }

// get 调一个 GET 接口。非 2xx 和 errcode≠0 都作为错误返回，span 同时标错（微信的业务错误 HTTP 状态恒为 200，尾部采样才会
// 保留失败的登录）。
func (c *wechatClient) get(ctx context.Context, path string, q url.Values, out wechatResponse) error {
	req := httpclient.Request{Method: http.MethodGet, Template: path, Path: path, Query: q}
	return c.http.Do(ctx, req, func(r *httpclient.Response) error {
		if !r.OK() {
			return fmt.Errorf("unexpected status %d", r.Status)
		}
		if err := json.Unmarshal(r.Body, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		return out.err()
	})
}

// wechatError 是微信的出错返回：HTTP 状态恒为 200，错误在 body 的 errcode/errmsg 里。
type wechatError struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

func (e wechatError) err() error {
	if e.ErrCode == 0 {
		return nil
	}
	apiErr := &errcodeError{code: e.ErrCode, msg: e.ErrMsg}
	if e.ErrCode == 40226 {
		return fmt.Errorf("%w: %w", ErrHighRiskUser, apiErr)
	}
	return apiErr
}

// errcodeError 是 errcode≠0 的返回。只经 httpclient.Do 返回，前缀由它加；errcode 是 httpclient 的 error_type（有限的
// 枚举），失败的登录能按错误码统计。
type errcodeError struct {
	code int
	msg  string
}

func (e *errcodeError) Error() string     { return fmt.Sprintf("errcode=%d errmsg=%s", e.code, e.msg) }
func (e *errcodeError) ErrorType() string { return strconv.Itoa(e.code) }

// snsToken 是 sns/oauth2/access_token 的返回。官方文档把 is_snapshotuser 列为这个接口的返回
// 字段（userinfo 不一定带），所以换完 token 就要检查。
type snsToken struct {
	wechatError
	AccessToken    string `json:"access_token"`
	OpenID         string `json:"openid"`
	UnionID        string `json:"unionid"`
	IsSnapshotUser int    `json:"is_snapshotuser"`
}

// jscode2Session 是 sns/jscode2session 的返回。
type jscode2Session struct {
	wechatError
	OpenID     string `json:"openid"`
	UnionID    string `json:"unionid"`
	SessionKey string `json:"session_key"`
}

// snsUserInfo 是 sns/userinfo 的返回。is_snapshotuser=1 是网页快照页的虚拟账号，
// 一律拒绝；nickname 可能为空（用户没设昵称）。
type snsUserInfo struct {
	wechatError
	OpenID         string `json:"openid"`
	Nickname       string `json:"nickname"`
	HeadImgURL     string `json:"headimgurl"`
	UnionID        string `json:"unionid"`
	IsSnapshotUser int    `json:"is_snapshotuser"`
}

func (c *wechatClient) oauthAccessToken(ctx context.Context, app WeChatApp, code string) (snsToken, error) {
	var t snsToken
	q := url.Values{
		"appid":      {app.AppID},
		"secret":     {app.Secret},
		"code":       {code},
		"grant_type": {"authorization_code"},
	}
	err := c.get(ctx, "/sns/oauth2/access_token", q, &t)
	return t, err
}

func (c *wechatClient) code2Session(ctx context.Context, app WeChatApp, code string) (jscode2Session, error) {
	var s jscode2Session
	q := url.Values{
		"appid":      {app.AppID},
		"secret":     {app.Secret},
		"js_code":    {code},
		"grant_type": {"authorization_code"},
	}
	err := c.get(ctx, "/sns/jscode2session", q, &s)
	return s, err
}

func (c *wechatClient) snsUserInfo(ctx context.Context, accessToken, openid string) (snsUserInfo, error) {
	var u snsUserInfo
	q := url.Values{
		"access_token": {accessToken},
		"openid":       {openid},
		"lang":         {"zh_CN"},
	}
	err := c.get(ctx, "/sns/userinfo", q, &u)
	return u, err
}

// requireUnionID 把"没有 unionid"统一成 ErrNoUnionID：上线前的开放平台绑定没完成时
// 这里最容易漏，登录必须失败并留下可报警的错误，不能静默退化成 openid。
func requireUnionID(unionid string) error {
	if unionid == "" {
		return ErrNoUnionID
	}
	return nil
}

// checkSnapshot 拒绝网页快照页的虚拟账号。
func checkSnapshot(isSnapshotUser int) error {
	if isSnapshotUser == 1 {
		return ErrSnapshotUser
	}
	return nil
}

// wechatBrowser 是网站应用扫码（snsapi_login）和服务号网页授权（snsapi_userinfo）
// 共用的浏览器路径：code 换 sns access_token，再拉 userinfo 取昵称头像。
type wechatBrowser struct {
	app    WeChatApp
	client *wechatClient
	// authorize 拼授权链接；服务号的 state 只能是 a-zA-Z0-9、不超过 128 字节，发起方
	// 按此约束生成 state。参数顺序按官方文档：appid、redirect_uri、response_type、
	// scope、state。
	authorize func(app WeChatApp, p AuthorizeParams) string
}

// WeChatWeb 是开放平台网站应用的扫码登录（PC 浏览器）。
func WeChatWeb(app WeChatApp, opts WeChatOptions) Provider {
	return &wechatBrowser{
		app:    app,
		client: newWeChatClient(opts),
		authorize: func(app WeChatApp, p AuthorizeParams) string {
			q := url.Values{}
			q.Set("appid", app.AppID)
			q.Set("redirect_uri", p.RedirectURI)
			q.Set("response_type", "code")
			q.Set("scope", "snsapi_login")
			q.Set("state", p.State)
			return "https://open.weixin.qq.com/connect/qrconnect?" + q.Encode() + "#wechat_redirect"
		},
	}
}

// WeChatMP 是服务号的网页授权（微信内置浏览器），仅限已认证服务号，scope 必须
// 是 snsapi_userinfo——snsapi_base 不返回 unionid。授权必须由用户点击触发，否则
// 页面落入网页快照页。
func WeChatMP(app WeChatApp, opts WeChatOptions) Provider {
	return &wechatBrowser{
		app:    app,
		client: newWeChatClient(opts),
		authorize: func(app WeChatApp, p AuthorizeParams) string {
			q := url.Values{}
			q.Set("appid", app.AppID)
			q.Set("redirect_uri", p.RedirectURI)
			q.Set("response_type", "code")
			q.Set("scope", "snsapi_userinfo")
			q.Set("state", p.State)
			return "https://open.weixin.qq.com/connect/oauth2/authorize?" + q.Encode() + "#wechat_redirect"
		},
	}
}

// Capabilities：微信不支持 PKCE 和 nonce。
func (w *wechatBrowser) Capabilities() BrowserCapabilities { return BrowserCapabilities{} }

func (w *wechatBrowser) AuthorizeURL(p AuthorizeParams) string {
	return w.authorize(w.app, p)
}

func (w *wechatBrowser) Exchange(ctx context.Context, p ExchangeParams) (Identity, error) {
	// 服务号网页快照页的回调带 is_snapshotuser=1，不用换 token 就能拒绝。
	if p.Callback.Get("is_snapshotuser") == "1" {
		return Identity{}, ErrSnapshotUser
	}
	if p.Code == "" {
		return Identity{}, ErrMissingCredential
	}
	t, err := w.client.oauthAccessToken(ctx, w.app, p.Code)
	if err != nil {
		return Identity{}, err
	}
	if err := checkSnapshot(t.IsSnapshotUser); err != nil {
		return Identity{}, err
	}
	u, err := w.client.snsUserInfo(ctx, t.AccessToken, t.OpenID)
	if err != nil {
		return Identity{}, err
	}
	if err := checkSnapshot(u.IsSnapshotUser); err != nil {
		return Identity{}, err
	}
	unionid := u.UnionID
	if unionid == "" {
		unionid = t.UnionID
	}
	if err := requireUnionID(unionid); err != nil {
		return Identity{}, err
	}
	return Identity{
		Provider:  ProviderWeChat,
		Subject:   unionid,
		Name:      u.Nickname,
		AvatarURL: u.HeadImgURL,
		WeChat:    &WeChatIDs{AppID: w.app.AppID, OpenID: t.OpenID},
	}, nil
}

// wechatMiniprogram 是小程序的 wx.login 路径：code2session 直接换 openid + unionid。
// 登录不用 session_key：不解密开放数据（手机号用 code 换号）；需要它的调用见 WeChatMiniSessions。
type wechatMiniprogram struct {
	app    WeChatApp
	client *wechatClient
}

// WeChatMiniprogram 是小程序登录。
func WeChatMiniprogram(app WeChatApp, opts WeChatOptions) Native {
	return &wechatMiniprogram{app: app, client: newWeChatClient(opts)}
}

func (w *wechatMiniprogram) Capabilities() NativeCapabilities { return NativeCapabilities{} }

func (w *wechatMiniprogram) VerifyNative(ctx context.Context, cred NativeCredential) (Identity, error) {
	if cred.Code == "" {
		return Identity{}, ErrMissingCredential
	}
	s, err := w.client.code2Session(ctx, w.app, cred.Code)
	if err != nil {
		return Identity{}, err
	}
	if err := requireUnionID(s.UnionID); err != nil {
		return Identity{}, err
	}
	return Identity{
		Provider: ProviderWeChat,
		Subject:  s.UnionID,
		WeChat:   &WeChatIDs{AppID: w.app.AppID, OpenID: s.OpenID},
	}, nil
}

// WeChatMiniSession 是小程序 code2session 的结果。SessionKey 是用户当前的会话密钥（同一用户同一时刻只有一个有效，之后
// 再 wx.login 就会失效）：只给需要用户态签名的调用（如小程序虚拟支付下单）现算现用，不下发、不保存。
type WeChatMiniSession struct {
	OpenID     string
	UnionID    string
	SessionKey string
}

// WeChatMiniSessions 用 wx.login 的 code 换小程序会话，与小程序登录（WeChatMiniprogram）是同一个 code2session。
type WeChatMiniSessions struct {
	app    WeChatApp
	client *wechatClient
}

// NewWeChatMiniSessions 构造小程序会话的换取方。
func NewWeChatMiniSessions(app WeChatApp, opts WeChatOptions) *WeChatMiniSessions {
	return &WeChatMiniSessions{app: app, client: newWeChatClient(opts)}
}

// Session 换一次会话；code 只能用一次。
func (s *WeChatMiniSessions) Session(ctx context.Context, code string) (WeChatMiniSession, error) {
	if code == "" {
		return WeChatMiniSession{}, ErrMissingCredential
	}
	r, err := s.client.code2Session(ctx, s.app, code)
	var rejected *errcodeError
	if errors.As(err, &rejected) {
		return WeChatMiniSession{}, fmt.Errorf("%w: %w", ErrCodeRejected, err)
	}
	if err != nil {
		return WeChatMiniSession{}, err
	}
	return WeChatMiniSession{OpenID: r.OpenID, UnionID: r.UnionID, SessionKey: r.SessionKey}, nil
}

// wechatAppNative 是移动应用 SDK 授权（scope snsapi_userinfo）后的服务端校验，
// 和浏览器路径共用 code 换 token + userinfo。
type wechatAppNative struct {
	app    WeChatApp
	client *wechatClient
}

// WeChatAppNative 是 Android/iOS App 的微信登录。
func WeChatAppNative(app WeChatApp, opts WeChatOptions) Native {
	return &wechatAppNative{app: app, client: newWeChatClient(opts)}
}

func (w *wechatAppNative) Capabilities() NativeCapabilities { return NativeCapabilities{} }

func (w *wechatAppNative) VerifyNative(ctx context.Context, cred NativeCredential) (Identity, error) {
	if cred.Code == "" {
		return Identity{}, ErrMissingCredential
	}
	t, err := w.client.oauthAccessToken(ctx, w.app, cred.Code)
	if err != nil {
		return Identity{}, err
	}
	if err := checkSnapshot(t.IsSnapshotUser); err != nil {
		return Identity{}, err
	}
	u, err := w.client.snsUserInfo(ctx, t.AccessToken, t.OpenID)
	if err != nil {
		return Identity{}, err
	}
	if err := checkSnapshot(u.IsSnapshotUser); err != nil {
		return Identity{}, err
	}
	unionid := u.UnionID
	if unionid == "" {
		unionid = t.UnionID
	}
	if err := requireUnionID(unionid); err != nil {
		return Identity{}, err
	}
	return Identity{
		Provider:  ProviderWeChat,
		Subject:   unionid,
		Name:      u.Nickname,
		AvatarURL: u.HeadImgURL,
		WeChat:    &WeChatIDs{AppID: w.app.AppID, OpenID: t.OpenID},
	}, nil
}
