// Package wechatpay 是微信支付 APIv3（直连商户）的协议实现：请求签名、应答和通知的验签、通知解密、下单、查单、关单、
// 调起支付的签名、退款和退款查询。只做协议，不认识订单和业务。验签只支持微信支付公钥模式（公钥 ID 以 PUB_KEY_ID_ 开头），不支持
// 平台证书模式。
package wechatpay

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"app.local/internal/platform/httpclient"
)

// DefaultBaseURL 是 APIv3 的主域名。
const DefaultBaseURL = "https://api.mch.weixin.qq.com"

// Config 是一个商户号的凭证。
type Config struct {
	MchID string
	// APIv3Key 是解密通知用的 APIv3 密钥，32 字节。
	APIv3Key string
	// PrivateKey 是商户 API 私钥，CertSerial 是对应的商户 API 证书序列号：请求和调起支付参数用它签名。
	PrivateKey *rsa.PrivateKey
	CertSerial string
	// PublicKeyID、PublicKey 是微信支付公钥和它的 ID：验证应答和通知的签名。
	PublicKeyID string
	PublicKey   *rsa.PublicKey
	// BaseURL 为空时用 DefaultBaseURL，测试换成 httptest 服务器的地址。
	BaseURL string
	// Now 为 nil 时用 time.Now，测试用它固定签名的时间戳。
	Now func() time.Time
	// Metrics 是出站调用的指标（进程里一份），为 nil 时不记。
	Metrics *httpclient.Metrics
}

// Validate 检查凭证是否齐全、格式是否正确。
func (c Config) Validate() error {
	switch {
	case c.MchID == "":
		return errors.New("wechatpay: missing merchant id")
	case len(c.APIv3Key) != 32:
		return errors.New("wechatpay: APIv3 key must be 32 bytes")
	case c.PrivateKey == nil || c.CertSerial == "":
		return errors.New("wechatpay: missing merchant private key or certificate serial")
	case c.PublicKey == nil || c.PublicKeyID == "":
		return errors.New("wechatpay: missing wechatpay public key or its id")
	}
	return nil
}

// Client 调用一个商户号的 APIv3，出站调用经 httpclient。
type Client struct {
	cfg  Config
	http *httpclient.Client
}

// New 构造客户端；cfg 要先通过 Validate。BaseURL 不是绝对地址时报错。
func New(cfg Config) (*Client, error) {
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	hc, err := httpclient.New(httpclient.Config{Service: "wechatpay", BaseURL: cfg.BaseURL, Metrics: cfg.Metrics})
	if err != nil {
		return nil, err
	}
	return &Client{cfg: cfg, http: hc}, nil
}

// APIError 是 APIv3 的错误应答（非 2xx），Code 是微信支付的错误码，如 ORDER_NOT_EXIST。错误应答不验签，只用于判断
// 错误类型。只经 httpclient.Do 返回，前缀由它加。
type APIError struct {
	Status  int
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *APIError) Error() string {
	return fmt.Sprintf("status %d code %s: %s", e.Status, e.Code, e.Message)
}

// ErrorType 是 httpclient 的 error_type：错误码是有限的枚举，付款前查单的 ORDER_NOT_EXIST 这类预期结果能在告警里排除。
// 应答体不是错误 JSON 时为空，退回状态码。
func (e *APIError) ErrorType() string { return e.Code }

// Is 让有约定含义的错误码可以用 errors.Is 判断，如 errors.Is(err, ErrOrderNotExist)。
func (e *APIError) Is(target error) bool {
	known, ok := codeErrors[e.Code]
	return ok && known == target
}

// do 签名并发送请求，验证 2xx 应答的签名后把应答体解码进 out（out 为 nil 时不解码）。op 是 span 名里的操作名，
// template 是路径模板：span 不记订单号这类高基数的值。非 2xx 返回 *APIError（错误应答不验签，只用于判断错误类型）。
func (c *Client) do(ctx context.Context, op, template, method, path string, query url.Values, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return fmt.Errorf("wechatpay: %s: encode request: %w", op, err)
		}
	}
	req := httpclient.Request{Method: method, Op: op, Template: template, Path: path, Query: query, Body: payload,
		Header: http.Header{"Accept": {"application/json"}}}
	auth, err := c.authorization(method, req.Target(), payload)
	if err != nil {
		return fmt.Errorf("wechatpay: %s: %w", op, err)
	}
	req.Header.Set("Authorization", auth)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.http.Do(ctx, req, func(r *httpclient.Response) error {
		if !r.OK() {
			apiErr := &APIError{Status: r.Status}
			_ = json.Unmarshal(r.Body, apiErr)
			return apiErr
		}
		if err := c.verify(r.Header, r.Body); err != nil {
			return fmt.Errorf("response %w", err)
		}
		if out == nil || len(r.Body) == 0 {
			return nil
		}
		if err := json.Unmarshal(r.Body, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		return nil
	})
}
