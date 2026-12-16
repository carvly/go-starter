// Package llm 是 OpenAI 兼容的 Chat Completions 客户端（非流式），OpenAI、火山方舟、DeepSeek、阿里云百炼兼容模式、
// Moonshot、智谱都提供这个协议，换服务商只改配置。不认识业务：模型、消息和参数都由调用方给。
//
// 固定做好的几件事：
//   - 出站经 internal/platform/httpclient：span、出站指标、错误不带 URL、应答上限与其它外部服务相同；
//   - 时限只认调用方的 ctx：ctx 没有截止时间时不发请求（ErrNoDeadline），内部只有一个不可配置的兜底上限；
//   - 只有 finish_reason=stop 且文本非空才算成功，被截断、被拦截和其它取值都返回错误，不把文本交给调用方；
//   - 错误类别是固定集合（见 Retryable），经 httpclient.ErrorType 读取，与出站指标的 error_type 同值；
//   - 提示词、输出文本和服务商的错误说明（会回显输入片段）不进错误、日志、span 和指标；
//   - token 用量记进 llm_tokens_total（见 Metrics）。
//
// 有意不做的：重试（由调用方按 Retryable 决定）、流式、工具调用、多模态、服务商私有参数。
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"app.local/internal/platform/httpclient"
)

// fallbackTimeout 是一次调用的兜底上限，不可配置：时限由调用方 ctx 的截止时间决定，它只保证连接不会无限挂着。
// 取得足够大，任何正常的 ctx 截止时间都先于它生效。
const fallbackTimeout = 10 * time.Minute

// 应答阶段的错误类别，与 httpclient 的 ErrorTypeTimeout、ErrorTypeCanceled、ErrorTypeTransport、
// ErrorTypeResponseTooLarge 一起构成 Chat 记进指标的全部取值。
const (
	ErrorTypeRateLimited      = "rate_limited"      // 429
	ErrorTypeServer           = "server"            // 5xx
	ErrorTypeAuth             = "auth"              // 401、403
	ErrorTypeBadRequest       = "bad_request"       // 其它非 2xx：模型不存在、参数错误、输入审核不通过、地址配错（3xx）
	ErrorTypeTruncated        = "truncated"         // finish_reason=length：被 max_tokens 截断
	ErrorTypeContentFilter    = "content_filter"    // finish_reason=content_filter：输出被服务商的审核拦下
	ErrorTypeUnexpectedFinish = "unexpected_finish" // 其它 finish_reason
	ErrorTypeEmpty            = "empty"             // 没有候选，或 stop 但文本为空
	ErrorTypeDecode           = "decode"            // 应答不是预期的 JSON
)

var (
	// ErrNoDeadline 是 ctx 没有截止时间：调用方的缺陷，不发请求、不记指标。
	ErrNoDeadline = errors.New("llm: context has no deadline")
	// ErrInvalidRequest 是 Request 不完整或不合法：调用方的缺陷，不发请求、不记指标。
	ErrInvalidRequest = errors.New("llm: invalid request")
)

// Config 是客户端配置。
type Config struct {
	// BaseURL 含 API 前缀，如 https://ark.cn-beijing.volces.com/api/v3；请求发到 BaseURL + /chat/completions。
	BaseURL string
	APIKey  string
	// HTTPMetrics 是出站耗时（进程里的那一份），nil 时不记。
	HTTPMetrics *httpclient.Metrics
	// Metrics 是 token 用量，nil 时不记。
	Metrics *Metrics
	// Transport 为 nil 时用 http.DefaultTransport；测试打桩从这里扩展。
	Transport http.RoundTripper
}

// Client 可以并发使用。
type Client struct {
	http    *httpclient.Client
	apiKey  string
	metrics *Metrics
}

// New 构造客户端；BaseURL 必须是绝对地址，APIKey 不能为空。
func New(cfg Config) (*Client, error) {
	if cfg.APIKey == "" {
		return nil, errors.New("llm: missing api key")
	}
	c, err := httpclient.New(httpclient.Config{
		Service: "llm", BaseURL: cfg.BaseURL, Timeout: fallbackTimeout, Metrics: cfg.HTTPMetrics, Transport: cfg.Transport,
	})
	if err != nil {
		return nil, err
	}
	return &Client{http: c, apiKey: cfg.APIKey, metrics: cfg.Metrics}, nil
}

// Message 是一条消息，Role 是 system、user 或 assistant。
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Request 是一次对话。
type Request struct {
	// Model 是服务商的模型名或接入点 ID，必填。
	Model    string
	Messages []Message
	// Temperature 为 nil 时不发送，用服务商的默认值（0 是合法取值）。
	Temperature *float64
	// MaxTokens 为 0 时不发送。
	MaxTokens int
	// JSON 为 true 时要求输出 JSON 对象（response_format json_object）。
	JSON bool
}

func (r Request) validate() error {
	switch {
	case strings.TrimSpace(r.Model) == "":
		return fmt.Errorf("%w: missing model", ErrInvalidRequest)
	case len(r.Messages) == 0:
		return fmt.Errorf("%w: missing messages", ErrInvalidRequest)
	case r.MaxTokens < 0:
		return fmt.Errorf("%w: negative max tokens", ErrInvalidRequest)
	case r.Temperature != nil && (math.IsNaN(*r.Temperature) || math.IsInf(*r.Temperature, 0)):
		return fmt.Errorf("%w: temperature must be finite", ErrInvalidRequest)
	}
	for i, m := range r.Messages {
		switch m.Role {
		case "system", "user", "assistant":
		default:
			return fmt.Errorf("%w: message %d has unsupported role", ErrInvalidRequest, i)
		}
	}
	return nil
}

// Response 是第一个候选。
type Response struct {
	// ID 是应答体的 id，排查时与服务商对账。
	ID string
	// Model 是服务商实际使用的模型。
	Model string
	Text  string
	// PromptTokens、CompletionTokens 在服务商没返回用量时为 nil。
	PromptTokens, CompletionTokens *int64
}

type responseFormat struct {
	Type string `json:"type"`
}

type chatRequest struct {
	Model          string          `json:"model"`
	Messages       []Message       `json:"messages"`
	Temperature    *float64        `json:"temperature,omitempty"`
	MaxTokens      int             `json:"max_tokens,omitempty"`
	ResponseFormat *responseFormat `json:"response_format,omitempty"`
}

type chatResponse struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Message      Message `json:"message"`
		FinishReason string  `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
}

// Chat 发送一次对话，返回第一个候选。ctx 必须带截止时间。
func (c *Client) Chat(ctx context.Context, req Request) (Response, error) {
	if _, ok := ctx.Deadline(); !ok {
		return Response{}, ErrNoDeadline
	}
	if err := req.validate(); err != nil {
		return Response{}, err
	}
	cr := chatRequest{Model: req.Model, Messages: req.Messages, Temperature: req.Temperature, MaxTokens: req.MaxTokens}
	if req.JSON {
		cr.ResponseFormat = &responseFormat{Type: "json_object"}
	}
	body, err := json.Marshal(cr)
	if err != nil {
		return Response{}, fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	var out Response
	err = c.http.Do(ctx, httpclient.Request{
		Method: http.MethodPost, Op: "chat", Template: "/chat/completions", Path: "/chat/completions", Body: body,
		Header: http.Header{"Authorization": {"Bearer " + c.apiKey}, "Content-Type": {"application/json"}},
	}, func(r *httpclient.Response) error {
		var err error
		out, err = c.decode(req.Model, r)
		return err
	})
	if err != nil {
		return Response{}, err
	}
	return out, nil
}

func (c *Client) decode(model string, r *httpclient.Response) (Response, error) {
	if !r.OK() {
		return Response{}, statusError(r.Status, r.Body)
	}
	var cr chatResponse
	if err := json.Unmarshal(r.Body, &cr); err != nil {
		return Response{}, &apiError{typ: ErrorTypeDecode, status: r.Status}
	}
	var out Response
	if u := cr.Usage; u != nil {
		out.PromptTokens, out.CompletionTokens = &u.PromptTokens, &u.CompletionTokens
		// 被截断、被拦截的应答同样计费，先记用量再判断结果。
		c.metrics.add(model, u.PromptTokens, u.CompletionTokens)
	}
	if len(cr.Choices) == 0 {
		return Response{}, &apiError{typ: ErrorTypeEmpty, status: r.Status}
	}
	choice := cr.Choices[0]
	switch choice.FinishReason {
	case "stop":
	case "length":
		return Response{}, &apiError{typ: ErrorTypeTruncated, status: r.Status}
	case "content_filter":
		return Response{}, &apiError{typ: ErrorTypeContentFilter, status: r.Status}
	default:
		return Response{}, &apiError{typ: ErrorTypeUnexpectedFinish, status: r.Status, code: identifier(choice.FinishReason)}
	}
	if strings.TrimSpace(choice.Message.Content) == "" {
		return Response{}, &apiError{typ: ErrorTypeEmpty, status: r.Status}
	}
	out.ID, out.Model, out.Text = cr.ID, cr.Model, choice.Message.Content
	return out, nil
}

// Retryable 报告 Chat 返回的错误是否值得重试：超时、取消、网络错误、限流、服务商 5xx、空应答。调用方缺陷、鉴权、
// 请求被拒、截断、拦截、应答过大或格式不对时重试也是同样的结果。
func Retryable(err error) bool {
	switch httpclient.ErrorType(err) {
	case httpclient.ErrorTypeTimeout, httpclient.ErrorTypeCanceled, httpclient.ErrorTypeTransport,
		ErrorTypeRateLimited, ErrorTypeServer, ErrorTypeEmpty:
		return true
	}
	return false
}

// apiError 是服务商的错误应答或不可用的应答。code 是服务商的错误码或未知的 finish_reason，只在形如标识符时保留；
// 服务商的错误说明会回显输入片段，不保留。
type apiError struct {
	typ    string
	status int
	code   string
}

func (e *apiError) Error() string {
	msg := fmt.Sprintf("%s (status %d)", e.typ, e.status)
	if e.code != "" {
		msg += ": " + e.code
	}
	return msg
}

// ErrorType 让 httpclient 按固定的类别记指标，不用服务商的原始错误码（取值不受控）。
func (e *apiError) ErrorType() string { return e.typ }

func statusError(status int, body []byte) *apiError {
	e := &apiError{status: status}
	switch {
	case status == http.StatusTooManyRequests:
		e.typ = ErrorTypeRateLimited
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		e.typ = ErrorTypeAuth
	case status >= 500:
		e.typ = ErrorTypeServer
	default:
		e.typ = ErrorTypeBadRequest
	}
	var er struct {
		Error struct {
			Code json.RawMessage `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &er) == nil {
		var s string
		if json.Unmarshal(er.Error.Code, &s) != nil {
			s = string(er.Error.Code) // 数字错误码
		}
		e.code = identifier(s)
	}
	return e
}

// identifier 只保留形如标识符的值（字母、数字和 _.-，最长 64），其余丢弃：服务商的错误码和 finish_reason 本该如此，
// 不是的话可能带了输入片段。
func identifier(s string) string {
	if s == "" || len(s) > 64 {
		return ""
	}
	for _, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-'
		if !ok {
			return ""
		}
	}
	return s
}
