// Package aliyun 是阿里云短信服务（dysmsapi 2017-05-25）的协议实现：V3 请求签名（ACS3-HMAC-SHA256）和 SendSms。
// 只发验证码短信，不认识用户和用途；签名、模板在阿里云控制台申请，模板的变量名固定为 TemplateParamName。
package aliyun

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"app.local/internal/kit/secrand"
	"app.local/internal/platform/httpclient"
)

const (
	// DefaultEndpoint 是中国站的短信服务地址；国际站等其它地域通过 Config.Endpoint 覆盖。
	DefaultEndpoint = "dysmsapi.aliyuncs.com"
	apiVersion      = "2017-05-25"
	// TemplateParamName 是验证码在短信模板里的变量名：模板写成"您的验证码为 ${code}……"。
	TemplateParamName = "code"
	algorithm         = "ACS3-HMAC-SHA256"
)

// Config 是一个阿里云账号的短信配置。
type Config struct {
	AccessKeyID     string
	AccessKeySecret string
	// SignName 是审核通过的短信签名，TemplateCode 是审核通过的验证码模板（如 SMS_15305****）。
	SignName     string
	TemplateCode string
	// Endpoint 为空时用 DefaultEndpoint；BaseURL 为空时是 https://<Endpoint>，测试换成 httptest 服务器的地址。
	Endpoint string
	BaseURL  string
	// Now、Nonce 为 nil 时用当前时间和随机串，测试用它们固定签名。
	Now   func() time.Time
	Nonce func() string
	// Metrics 是出站调用的指标（进程里一份），为 nil 时不记。
	Metrics *httpclient.Metrics
}

// Validate 检查配置是否齐全。
func (c Config) Validate() error {
	if c.AccessKeyID == "" || c.AccessKeySecret == "" || c.SignName == "" || c.TemplateCode == "" {
		return errors.New("aliyun sms: access key id, access key secret, sign name and template code are required")
	}
	return nil
}

// Client 调用短信服务，出站调用经 httpclient。
type Client struct {
	cfg  Config
	host string
	http *httpclient.Client
}

func New(cfg Config) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	host := cfg.Endpoint
	if host == "" {
		host = DefaultEndpoint
	}
	base := cfg.BaseURL
	if base == "" {
		base = "https://" + host
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Nonce == nil {
		cfg.Nonce = func() string { return secrand.Hex(16) }
	}
	h, err := httpclient.New(httpclient.Config{Service: "aliyun_sms", BaseURL: base, Metrics: cfg.Metrics})
	if err != nil {
		return nil, err
	}
	return &Client{cfg: cfg, host: host, http: h}, nil
}

// APIError 是短信服务返回的业务错误（Code 不是 OK）。只带 Code 和 RequestId：Message 可能回显号码，不进错误和日志。
type APIError struct {
	Code      string
	RequestID string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("aliyun sms: %s (request id %s)", e.Code, e.RequestID)
}

// ErrorType 是 httpclient 记进指标的错误类别，取值有限：流控、号码不合法单独统计，其余归为 api_error。
func (e *APIError) ErrorType() string {
	switch e.Code {
	case "isv.BUSINESS_LIMIT_CONTROL":
		return "business_limit_control"
	case "isv.MOBILE_NUMBER_ILLEGAL":
		return "mobile_number_illegal"
	}
	return "api_error"
}

// SendVerificationCode 给一个号码发验证码短信。phone 是 E.164（+8613800000000）：去掉 +，国内号码带 86 前缀、国际号码
// 带国家码，都是短信服务接受的写法。不重试：官方说明短信接口不保证幂等，超时后由调用方决定是否重发。
func (c *Client) SendVerificationCode(ctx context.Context, phone, code string) error {
	param, err := json.Marshal(map[string]string{TemplateParamName: code})
	if err != nil {
		return fmt.Errorf("aliyun sms: %w", err)
	}
	form := url.Values{
		"PhoneNumbers":  {strings.TrimPrefix(phone, "+")},
		"SignName":      {c.cfg.SignName},
		"TemplateCode":  {c.cfg.TemplateCode},
		"TemplateParam": {string(param)},
	}
	body := []byte(form.Encode())
	header := http.Header{}
	header.Set("Content-Type", "application/x-www-form-urlencoded")
	header.Set("Accept", "application/json")
	sig := signV3(signInput{
		method: http.MethodPost, host: c.host, action: "SendSms", version: apiVersion,
		date: c.cfg.Now().UTC().Format("2006-01-02T15:04:05Z"), nonce: c.cfg.Nonce(),
		contentType: "application/x-www-form-urlencoded", body: body,
		accessKeyID: c.cfg.AccessKeyID, accessKeySecret: c.cfg.AccessKeySecret,
	})
	for k, v := range sig {
		header.Set(k, v)
	}
	return c.http.Do(ctx, httpclient.Request{Method: http.MethodPost, Op: "SendSms", Path: "/", Header: header, Body: body},
		func(resp *httpclient.Response) error {
			var r struct {
				Code      string `json:"Code"`
				RequestID string `json:"RequestId"`
			}
			if err := json.Unmarshal(resp.Body, &r); err != nil || r.Code == "" {
				return fmt.Errorf("unexpected response: status %d", resp.Status)
			}
			if r.Code != "OK" {
				return &APIError{Code: r.Code, RequestID: r.RequestID}
			}
			return nil
		})
}

// signInput 是一次 V3 签名的全部输入。query 为空：参数都放在表单请求体里，由 x-acs-content-sha256 覆盖。
type signInput struct {
	method, host, action, version, date, nonce string
	query                                      url.Values
	contentType                                string
	body                                       []byte
	accessKeyID, accessKeySecret               string
}

// signV3 按 ACS3-HMAC-SHA256 计算签名，返回要加到请求上的头（含 Authorization）。
func signV3(in signInput) map[string]string {
	payloadHash := sha256Hex(in.body)
	headers := map[string]string{
		"host":                  in.host,
		"x-acs-action":          in.action,
		"x-acs-version":         in.version,
		"x-acs-date":            in.date,
		"x-acs-signature-nonce": in.nonce,
		"x-acs-content-sha256":  payloadHash,
	}
	if in.contentType != "" {
		headers["content-type"] = in.contentType
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var canonicalHeaders strings.Builder
	for _, k := range names {
		canonicalHeaders.WriteString(k + ":" + strings.TrimSpace(headers[k]) + "\n")
	}
	signedHeaders := strings.Join(names, ";")
	canonical := strings.Join([]string{
		in.method, "/", canonicalQuery(in.query), canonicalHeaders.String(), signedHeaders, payloadHash,
	}, "\n")
	stringToSign := algorithm + "\n" + sha256Hex([]byte(canonical))
	m := hmac.New(sha256.New, []byte(in.accessKeySecret))
	m.Write([]byte(stringToSign))
	signature := hex.EncodeToString(m.Sum(nil))

	out := map[string]string{}
	for k, v := range headers {
		if k != "host" && k != "content-type" {
			out[k] = v
		}
	}
	out["Authorization"] = algorithm + " Credential=" + in.accessKeyID + ",SignedHeaders=" + signedHeaders + ",Signature=" + signature
	return out
}

// canonicalQuery 按名字升序、RFC 3986 编码拼出查询串。
func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		for _, v := range q[k] {
			parts = append(parts, percentEncode(k)+"="+percentEncode(v))
		}
	}
	return strings.Join(parts, "&")
}

func percentEncode(s string) string {
	e := url.QueryEscape(s)
	return strings.NewReplacer("+", "%20", "*", "%2A", "%7E", "~").Replace(e)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
