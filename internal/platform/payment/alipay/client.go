// Package alipay 是支付宝开放平台（老网关 gateway.do，公钥模式，RSA2）的协议实现：请求签名、同步响应和异步通知的验签、
// 电脑网站 / 手机网站 / App 支付的支付串、查单、关单、退款和退款查询。只做协议，不认识订单和业务。不支持证书模式；支付
// 接口只有老网关，所以查单、关单、退款也走老网关，签名和验签只有一套。
package alipay

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"app.local/internal/platform/httpclient"
)

// DefaultGateway 是正式环境的网关。
const DefaultGateway = "https://openapi.alipay.com/gateway.do"

// shanghai 是支付宝所有时间字段的时区（请求的 timestamp、time_expire，通知和查单的时间），格式 yyyy-MM-dd HH:mm:ss。
var shanghai = time.FixedZone("CST", 8*3600)

const timeLayout = "2006-01-02 15:04:05"

// Config 是一个应用的凭证。
type Config struct {
	AppID string
	// PrivateKey 是应用私钥，AlipayPublicKey 是支付宝公钥（不是应用公钥），验证同步响应和异步通知。
	PrivateKey      *rsa.PrivateKey
	AlipayPublicKey *rsa.PublicKey
	// SellerID 是收款商户的支付宝用户号（2088 开头的 PID），通知里的 seller_id 必须是它。
	SellerID string
	// Gateway 为空时用 DefaultGateway，测试换成假服务器。
	Gateway string
	// Now 为 nil 时用 time.Now。
	Now func() time.Time
	// Metrics 是出站调用的指标（进程里一份），为 nil 时不记。
	Metrics *httpclient.Metrics
}

// Validate 检查凭证是否齐全。
func (c Config) Validate() error {
	switch {
	case c.AppID == "":
		return errors.New("alipay: missing app id")
	case c.PrivateKey == nil:
		return errors.New("alipay: missing app private key")
	case c.AlipayPublicKey == nil:
		return errors.New("alipay: missing alipay public key")
	case !strings.HasPrefix(c.SellerID, "2088"):
		return errors.New("alipay: seller id must be the merchant PID starting with 2088")
	}
	return nil
}

// Client 调用一个应用的开放平台接口，出站调用经 httpclient。
type Client struct {
	cfg  Config
	http *httpclient.Client
	// path 是网关地址里的路径（/gateway.do），请求都发到它。
	path string
}

// New 构造客户端；cfg 要先通过 Validate。Gateway 不是绝对地址时报错。
func New(cfg Config) (*Client, error) {
	if cfg.Gateway == "" {
		cfg.Gateway = DefaultGateway
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	u, err := url.Parse(cfg.Gateway)
	if err != nil {
		return nil, fmt.Errorf("alipay: gateway %q: %w", cfg.Gateway, err)
	}
	hc, err := httpclient.New(httpclient.Config{Service: "alipay", BaseURL: u.Scheme + "://" + u.Host, Metrics: cfg.Metrics})
	if err != nil {
		return nil, err
	}
	path := u.Path
	if path == "" {
		path = "/"
	}
	return &Client{cfg: cfg, http: hc, path: path}, nil
}

// AppID 是这个客户端的应用 ID。
func (c *Client) AppID() string { return c.cfg.AppID }

// 有约定含义的子错误码，用 errors.Is 判断（*APIError 实现了 Is）。
var (
	// ErrTradeNotExist 是交易不存在：ACQ.TRADE_NOT_EXIST。支付宝在用户输入支付密码后才创建交易，没打开收银台也是这样。
	ErrTradeNotExist = errors.New("alipay: trade does not exist")
)

// 退款查询的"交易不存在"是不带 ACQ. 前缀的 TRADE_NOT_EXIST。
var subCodeErrors = map[string]error{"ACQ.TRADE_NOT_EXIST": ErrTradeNotExist, "TRADE_NOT_EXIST": ErrTradeNotExist}

// APIError 是业务失败（code 不是 10000）或网关错误。只经 httpclient.Do 返回，前缀由它加。
type APIError struct {
	Code    string `json:"code"`
	Msg     string `json:"msg"`
	SubCode string `json:"sub_code"`
	SubMsg  string `json:"sub_msg"`
}

func (e *APIError) Error() string {
	return fmt.Sprintf("code %s %s, sub_code %s %s", e.Code, e.Msg, e.SubCode, e.SubMsg)
}

// ErrorType 是 httpclient 的 error_type：子错误码（没有时是网关错误码），都是有限的枚举，付款前查单的
// ACQ.TRADE_NOT_EXIST 这类预期结果能在告警里排除。
func (e *APIError) ErrorType() string {
	if e.SubCode != "" {
		return e.SubCode
	}
	return e.Code
}

// Is 让有约定含义的子错误码可以用 errors.Is 判断。
func (e *APIError) Is(target error) bool {
	known, ok := subCodeErrors[e.SubCode]
	return ok && known == target
}

// call 调一个服务端接口（查单、关单、退款）：公共参数和签名放在 URL 的查询串里，biz_content 放在表单请求体里；验证响应的签名
// 后把 <method>_response 解码进 out。span 名是接口名（低基数）。
func (c *Client) call(ctx context.Context, method string, biz any, out any) error {
	params, err := c.signedParams(method, biz, "", "")
	if err != nil {
		return err
	}
	content := params.Get("biz_content")
	params.Del("biz_content")
	req := httpclient.Request{
		Method: http.MethodPost, Op: method, Template: c.path, Path: c.path, Query: params,
		Header: http.Header{"Content-Type": {"application/x-www-form-urlencoded;charset=utf-8"}},
		Body:   []byte(url.Values{"biz_content": {content}}.Encode()),
	}
	return c.http.Do(ctx, req, func(r *httpclient.Response) error {
		if r.Status != http.StatusOK {
			return fmt.Errorf("unexpected status %d", r.Status)
		}
		raw, err := c.verifyResponse(method, r.Body)
		if err != nil {
			return err
		}
		var result struct{ APIError }
		if err := json.Unmarshal(raw, &result); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		if result.Code != "10000" {
			return &result.APIError
		}
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		return nil
	})
}

// responseNode 取出 <method>_response（网关错误时是 error_response）的原始字节和 sign：被签名的是这段原始子串，不能重新
// 序列化（json.RawMessage 保留原始字节）。
func responseNode(method string, data []byte) (json.RawMessage, string, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, "", fmt.Errorf("decode response: %w", err)
	}
	raw, ok := envelope[strings.ReplaceAll(method, ".", "_")+"_response"]
	if !ok {
		raw, ok = envelope["error_response"]
	}
	if !ok {
		return nil, "", errors.New("response has no result node")
	}
	var sig string
	if s, ok := envelope["sign"]; ok {
		if err := json.Unmarshal(s, &sig); err != nil {
			return nil, "", fmt.Errorf("decode sign: %w", err)
		}
	}
	return raw, sig, nil
}

// verifyResponse 验证同步响应的签名，返回结果节点的原始字节（没有签名时只接受失败的响应）。原文里有 \/ 时官方 SDK 会替换成 /
// 再验一次，这里照做。
func (c *Client) verifyResponse(method string, data []byte) (json.RawMessage, error) {
	raw, sig, err := responseNode(method, data)
	if err != nil {
		return nil, err
	}
	if sig == "" {
		// 失败的响应可能不带签名；成功的必须带，解码后按 code 判断。
		var r struct{ Code string }
		if err := json.Unmarshal(raw, &r); err != nil || r.Code == "10000" {
			return nil, fmt.Errorf("%w: missing sign", ErrSignature)
		}
		return raw, nil
	}
	if err := c.verify(string(raw), sig); err != nil {
		if !strings.Contains(string(raw), `\/`) || c.verify(strings.ReplaceAll(string(raw), `\/`, "/"), sig) != nil {
			return nil, err
		}
	}
	return raw, nil
}
