// Package httpclient 是调用外部 HTTP 服务（微信、支付渠道、商店等）的统一出口，固定做好每个出站调用都要做、漏掉一步就会
// 泄露密钥、带出高基数字段或悄悄改变请求的几件事：
//   - 每次调用一个 client span，只记方法、域名、端口、路径模板和状态码，不记完整 URL（查询串里常有 appid、secret、
//     access_token），provider 取自 ctx 里的 span（没有时不建 span）；
//   - 每次调用一个耗时观测（Config.Metrics，见 Metrics），标签只有外部服务名、操作名、状态码和错误类别；
//   - 返回的错误都带 "<Service> <Op>:" 前缀，不带 URL（剥掉 *url.Error 的外层）；
//   - 应答体有上限，超过时报 ErrResponseTooLarge；
//   - 默认不跟随重定向：3xx 原样交给 handle（跟随会把签过名的请求重发到别的地址，自定义头也会带过去）；
//   - 不向外部服务传播 traceparent（把内部 trace_id 发给外部没有收益）。
//
// 签名、鉴权、应答的解码和业务错误码由调用方在 Do 的 handle 里做；handle 返回的错误也会把 span 标成错误（如微信 HTTP 200
// 里的 errcode），Do 统一给它加前缀，handle 里和它返回的错误类型都不用再加。handle 的错误带 ErrorType() string 方法时
// （errors.As 能取到），返回值就是 error.type 和指标的 error_type，否则是状态码或 handle：外部服务的错误码（如查单时的
// ORDER_NOT_EXIST）这样能单独统计，告警可以排除业务上的预期结果。返回值必须是有限的枚举，空串表示不覆盖。Do 返回的
// 错误（请求不完整的 ErrInvalidRequest 除外）也带同一个值，经 ErrorType 读取，调用方按它判断能否重试，不另做分类。不用
// otelhttp.NewTransport：它把完整 URL 记进 url.full，且不能配置脱敏。
//
// 有意不做的：
//   - 不重试。支付类接口靠上层的幂等兜底（同一个订单号、同样的参数可以重发），要不要重试、重试几次由调用方决定；
//   - 不支持按请求覆盖超时和应答上限、请求绝对地址、流式读取应答。下载对账单之类的场景需要时再加；
//   - 不提供 *http.Client。只接受注入 *http.Client 或 http.RoundTripper 的官方 SDK（如 stripe-go、Google 的
//     androidpublisher）接入时再加：由这里构造一个带同样保证（span、指标、错误不带 URL、不跟随重定向、应答上限）的
//     *http.Client，操作名和路径模板由调用方传入的函数从 *http.Request 推出。
package httpclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	// DefaultTimeout 是一次调用（含读完应答）的默认超时。它是脱离请求 ctx 时（如 worker 里）的兜底上限，请求路径上
	// 真正起作用的是 ctx 的截止时间。
	DefaultTimeout = 10 * time.Second
	// DefaultMaxBodyBytes 是应答体的默认上限。
	DefaultMaxBodyBytes = 1 << 20
)

var (
	// ErrResponseTooLarge 是应答体超过 Config.MaxBodyBytes。
	ErrResponseTooLarge = errors.New("httpclient: response body too large")
	// ErrInvalidRequest 是 Request 不完整：方法为空、Op 和 Template 都为空，或 Path 不以 / 开头。这是调用方的缺陷，不发请求。
	ErrInvalidRequest = errors.New("httpclient: invalid request")
)

// 网络层和应答体的错误类别；状态码、handle 和 handle 错误自带的类别之外，error_type 只有这几种取值。
const (
	// ErrorTypeTimeout 是 ctx 截止或网络超时。
	ErrorTypeTimeout = "timeout"
	// ErrorTypeCanceled 是调用方取消（如进程关停），和网络故障是两回事。
	ErrorTypeCanceled = "canceled"
	// ErrorTypeTransport 是连接失败等其它网络错误。
	ErrorTypeTransport = "transport"
	// ErrorTypeResponseTooLarge 是应答体超过 Config.MaxBodyBytes。
	ErrorTypeResponseTooLarge = "response_too_large"
	// ErrorTypeBuildRequest 是构造 *http.Request 失败（方法不合法等）。
	ErrorTypeBuildRequest = "build_request"
	// ErrorTypeHandle 是 handle 返回了不带 ErrorType 的错误。
	ErrorTypeHandle = "handle"
)

// tracerName 是出站调用 span 的 instrumentation scope。
const tracerName = "app.local/internal/platform/httpclient"

// Config 是一个外部服务的客户端配置。
type Config struct {
	// Service 是外部服务的名字（如 wechat、wechatpay、alipay）：span 名和错误的前缀、指标的 peer 标签。
	Service string
	// BaseURL 是服务的地址（scheme + host[:port]，可以带路径前缀），Request.Path 拼在它后面。
	BaseURL string
	// Timeout 为 0 时用 DefaultTimeout。
	Timeout time.Duration
	// MaxBodyBytes 为 0 时用 DefaultMaxBodyBytes。
	MaxBodyBytes int64
	// FollowRedirects 为 true 时跟随 3xx（Go 默认的规则：最多 10 次，跨域时去掉 Authorization 和 Cookie，但不去掉其它
	// 自定义头）。默认 false：3xx 原样交给 handle。
	FollowRedirects bool
	// Metrics 为 nil 时不记指标。进程里只构造一个（组合根），经各模块的依赖传下来。
	Metrics *Metrics
	// Transport 为 nil 时用 http.DefaultTransport；代理、测试打桩从这里扩展。
	Transport http.RoundTripper
}

// Client 调用一个外部服务，可以并发使用。
type Client struct {
	cfg  Config
	base string
	host string
	port int
	http *http.Client
}

// New 构造客户端；Service 不能为空，BaseURL 必须是带 scheme 和 host 的绝对地址。
func New(cfg Config) (*Client, error) {
	if cfg.Service == "" {
		return nil, errors.New("httpclient: missing service name")
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("httpclient: %s: base url %q must be absolute", cfg.Service, cfg.BaseURL)
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.MaxBodyBytes == 0 {
		cfg.MaxBodyBytes = DefaultMaxBodyBytes
	}
	port := 443
	if u.Scheme == "http" {
		port = 80
	}
	if p := u.Port(); p != "" {
		port, _ = strconv.Atoi(p)
	}
	hc := &http.Client{Timeout: cfg.Timeout, Transport: cfg.Transport}
	if !cfg.FollowRedirects {
		hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	return &Client{cfg: cfg, base: strings.TrimSuffix(cfg.BaseURL, "/"), host: u.Hostname(), port: port, http: hc}, nil
}

// MustNew 同 New，配置不合法时 panic，只用于地址是常量或已经校验过的场景。
func MustNew(cfg Config) *Client {
	c, err := New(cfg)
	if err != nil {
		panic(err)
	}
	return c
}

// Request 是一次调用。
type Request struct {
	Method string
	// Op 是低基数的操作名：span 名是 "<Service> <Op>"，也是指标的 operation 标签；为空时用 "<Method> <Template>"。
	Op string
	// Template 是路径模板（如 /v3/pay/transactions/out-trade-no/{out_trade_no}），记进 url.template；没有路径参数时就是
	// 路径。Op 和 Template 至少要有一个。
	Template string
	// Path 是实际的路径（以 / 开头，相对 BaseURL），Query 是查询串：都只用于发请求，不进 span、指标和错误。
	Path  string
	Query url.Values
	// Header 是请求头（鉴权、Content-Type 等），按值逐个添加，键名会被规范化。
	Header http.Header
	// Body 是请求体，nil 表示没有。
	Body []byte
}

// Target 是请求的实际地址（路径加查询串），调用方签名时用（如微信支付的签名串要求路径和查询串）。
func (r Request) Target() string {
	if len(r.Query) == 0 {
		return r.Path
	}
	return r.Path + "?" + r.Query.Encode()
}

// op 是操作名；validate 保证它非空。
func (r Request) op() string {
	if r.Op != "" {
		return r.Op
	}
	return r.Method + " " + r.Template
}

func (r Request) validate() error {
	switch {
	case r.Method == "":
		return fmt.Errorf("%w: missing method", ErrInvalidRequest)
	case r.Op == "" && r.Template == "":
		return fmt.Errorf("%w: either Op or Template is required", ErrInvalidRequest)
	case !strings.HasPrefix(r.Path, "/"):
		return fmt.Errorf("%w: path must start with /", ErrInvalidRequest)
	}
	return nil
}

// Response 是读完的应答。
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// OK 报告状态码是否 2xx。
func (r *Response) OK() bool { return r.Status >= 200 && r.Status <= 299 }

// Do 发出请求、读完应答，再在 span 内调用 handle 解释应答（handle 为 nil 时只要求 2xx）。状态码 ≥ 400、网络错误、
// 应答过大或 handle 返回错误时 span 标成错误、指标记下错误类别。所有错误都带 "<Service> <Op>:" 前缀、不带 URL，
// errors.Is / errors.As 照常可用；除 ErrInvalidRequest 外都带这次调用的错误类别（ErrorType）。
func (c *Client) Do(ctx context.Context, req Request, handle func(*Response) error) (err error) {
	if err := req.validate(); err != nil {
		return fmt.Errorf("%s: %w", c.cfg.Service, err)
	}
	op := req.op()
	attrs := []attribute.KeyValue{
		attribute.String("http.request.method", req.Method), attribute.String("server.address", c.host),
		attribute.Int("server.port", c.port),
	}
	if req.Template != "" {
		attrs = append(attrs, attribute.String("url.template", req.Template))
	}
	ctx, span := trace.SpanFromContext(ctx).TracerProvider().Tracer(tracerName).Start(ctx, c.cfg.Service+" "+op,
		trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attrs...))
	start := time.Now()
	var status int
	var errType string
	defer func() {
		if err != nil || status >= 400 {
			if errType == "" {
				errType = "_OTHER"
			}
			span.SetAttributes(attribute.String("error.type", errType))
			span.SetStatus(codes.Error, c.cfg.Service+" request failed")
		}
		span.End()
		c.cfg.Metrics.observe(ctx, c.cfg.Service, op, status, errType, time.Since(start))
		if err != nil {
			err = &typedError{typ: errType, err: fmt.Errorf("%s %s: %w", c.cfg.Service, op, err)}
		}
	}()

	var body io.Reader
	if req.Body != nil {
		body = bytes.NewReader(req.Body)
	}
	hreq, err := http.NewRequestWithContext(ctx, req.Method, c.base+req.Target(), body)
	if err != nil {
		errType = ErrorTypeBuildRequest
		return fmt.Errorf("build request: %w", stripURL(err))
	}
	for k, vs := range req.Header {
		for _, v := range vs {
			hreq.Header.Add(k, v)
		}
	}
	resp, err := c.http.Do(hreq)
	if err != nil {
		errType = transportErrorType(err)
		return stripURL(err)
	}
	defer func() { _ = resp.Body.Close() }()
	status = resp.StatusCode
	span.SetAttributes(attribute.Int("http.response.status_code", status))
	if status >= 400 {
		errType = strconv.Itoa(status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, c.cfg.MaxBodyBytes+1))
	if err != nil {
		errType = transportErrorType(err)
		return fmt.Errorf("read response: %w", stripURL(err))
	}
	if int64(len(data)) > c.cfg.MaxBodyBytes {
		errType = ErrorTypeResponseTooLarge
		return fmt.Errorf("%w (limit %d bytes)", ErrResponseTooLarge, c.cfg.MaxBodyBytes)
	}
	r := &Response{Status: status, Header: resp.Header, Body: data}
	if handle == nil {
		if !r.OK() {
			if errType == "" {
				errType = strconv.Itoa(status)
			}
			return fmt.Errorf("unexpected status %d", status)
		}
		return nil
	}
	if err := handle(r); err != nil {
		var typed interface{ ErrorType() string }
		if errors.As(err, &typed) && typed.ErrorType() != "" {
			errType = typed.ErrorType()
		} else if errType == "" {
			errType = ErrorTypeHandle
		}
		return err
	}
	return nil
}

// transportErrorType 是网络层错误的类别：timeout（ctx 截止或网络超时）、canceled（调用方取消，和网络故障是两回事）、
// transport（其它）。
func transportErrorType(err error) string {
	var ne net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return ErrorTypeCanceled
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return ErrorTypeTimeout
	}
	return ErrorTypeTransport
}

// typedError 是 Do 记了 span 和指标之后返回的错误，typ 与记下的 error_type 同值。
type typedError struct {
	typ string
	err error
}

func (e *typedError) Error() string     { return e.err.Error() }
func (e *typedError) Unwrap() error     { return e.err }
func (e *typedError) ErrorType() string { return e.typ }

// ErrorType 是 Do 返回的错误的类别，与这次调用记进 span 的 error.type 和指标的 error_type 同值：ErrorType* 常量、状态码，
// 或 handle 错误自带的类别。err 不是 Do 返回的错误（包括请求不完整的 ErrInvalidRequest、调用 Do 之前的错误）时为空串。
func ErrorType(err error) string {
	var te *typedError
	if errors.As(err, &te) {
		return te.typ
	}
	return ""
}

// stripURL 去掉 *url.Error 的外层：它的文字带完整 URL（查询串里可能有 secret、access_token），错误会进日志。
func stripURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
