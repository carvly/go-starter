// Package miniapp 是微信小程序的服务端凭证：access_token。用 stable_token 接口（多个实例、多个进程各自获取互不作废），
// 进程内缓存、过期前刷新，不用强制刷新（force_refresh 会让其它实例手里的 token 过期）。
// 官方说明见 https://developers.weixin.qq.com/miniprogram/dev/server/API/mp-access-token/api_getstableaccesstoken.html。
package miniapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"app.local/internal/platform/httpclient"
)

const defaultAPIBase = "https://api.weixin.qq.com"

// refreshBefore 是 token 过期前多久就换新的：留出调用方拿到 token 再发请求的时间。
const refreshBefore = 5 * time.Minute

// Config 是小程序的 AppID、AppSecret。
type Config struct {
	AppID  string
	Secret string
	// APIBase 为空时用微信的正式地址，测试换成假服务器。
	APIBase string
	// Metrics 是出站调用的指标，为 nil 时不记。
	Metrics *httpclient.Metrics
	// Now 为 nil 时用 time.Now。
	Now func() time.Time
}

// Client 取小程序的 access_token。
type Client struct {
	cfg  Config
	http *httpclient.Client

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

// New 构造客户端。
func New(cfg Config) (*Client, error) {
	if cfg.AppID == "" || cfg.Secret == "" {
		return nil, errors.New("miniapp: app id and secret are required")
	}
	if cfg.APIBase == "" {
		cfg.APIBase = defaultAPIBase
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	h, err := httpclient.New(httpclient.Config{Service: "wechat", BaseURL: cfg.APIBase, Timeout: 5 * time.Second, Metrics: cfg.Metrics})
	if err != nil {
		return nil, err
	}
	return &Client{cfg: cfg, http: h}, nil
}

// AppID 是这个小程序的 AppID。
func (c *Client) AppID() string { return c.cfg.AppID }

type stableTokenResponse struct {
	ErrCode     int    `json:"errcode"`
	ErrMsg      string `json:"errmsg"`
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
}

// InvalidateAccessToken 丢掉缓存的 token（调用方收到微信说它已失效时调用），下次 AccessToken 重新取；缓存已经换成别的
// token 时不动。
func (c *Client) InvalidateAccessToken(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == token {
		c.token = ""
	}
}

// AccessToken 返回有效的 access_token：缓存的还没到刷新时间就直接用，否则向微信取一次。并发调用只取一次。
func (c *Client) AccessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.cfg.Now()
	if c.token != "" && now.Before(c.expiresAt.Add(-refreshBefore)) {
		return c.token, nil
	}
	body, err := json.Marshal(map[string]any{"grant_type": "client_credential", "appid": c.cfg.AppID, "secret": c.cfg.Secret})
	if err != nil {
		return "", err
	}
	var out stableTokenResponse
	err = c.http.Do(ctx, httpclient.Request{
		Method: http.MethodPost, Template: "/cgi-bin/stable_token", Path: "/cgi-bin/stable_token",
		Header: http.Header{"Content-Type": {"application/json"}}, Body: body,
	}, func(r *httpclient.Response) error {
		if !r.OK() {
			return fmt.Errorf("unexpected status %d", r.Status)
		}
		if err := json.Unmarshal(r.Body, &out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		if out.ErrCode != 0 || out.AccessToken == "" {
			return fmt.Errorf("errcode %d: %s", out.ErrCode, out.ErrMsg)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	c.token, c.expiresAt = out.AccessToken, now.Add(time.Duration(out.ExpiresIn)*time.Second)
	return c.token, nil
}
