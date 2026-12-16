package httpclient_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"app.local/internal/platform/httpclient"
	"app.local/internal/platform/tracing"
)

const secret = "app-secret-must-not-leak"

func traced(t *testing.T) (context.Context, *tracetest.SpanRecorder) {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	ctx, parent := tracing.NewWithProcessor(rec).Tracer("test").Start(t.Context(), "request")
	t.Cleanup(func() { parent.End() })
	return ctx, rec
}

func newClient(t *testing.T, h http.HandlerFunc, cfg httpclient.Config) *httpclient.Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	cfg.Service, cfg.BaseURL = "wechat", srv.URL
	return httpclient.MustNew(cfg)
}

// span 只带低基数的属性：方法、域名、端口、路径模板、状态码；查询串和实际路径都不出现，不向外部传播 traceparent。
func TestDo_SpanAndPropagation(t *testing.T) {
	ctx, rec := traced(t)
	var got *http.Request
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		got = r
		_, _ = w.Write([]byte(`{"ok":true}`))
	}, httpclient.Config{})
	var body string
	err := c.Do(ctx, httpclient.Request{
		Method: http.MethodGet, Template: "/sns/{kind}", Path: "/sns/jscode2session", Query: url.Values{"secret": {secret}},
		Header: http.Header{"Accept": {"application/json"}},
	}, func(r *httpclient.Response) error {
		body = string(r.Body)
		return nil
	})
	if err != nil || body != `{"ok":true}` {
		t.Fatalf("Do = %q %v", body, err)
	}
	if got.URL.Query().Get("secret") != secret || got.Header.Get("Accept") != "application/json" {
		t.Errorf("请求 = %v %v", got.URL, got.Header)
	}
	if got.Header.Get("traceparent") != "" {
		t.Error("不应向外部服务传播 traceparent")
	}
	spans := rec.Ended()
	if len(spans) != 1 || spans[0].Name() != "wechat GET /sns/{kind}" || spans[0].Status().Code == codes.Error {
		t.Fatalf("spans = %v", spans)
	}
	keys := map[string]bool{}
	for _, a := range spans[0].Attributes() {
		keys[string(a.Key)] = true
		if v := a.Value.String(); strings.Contains(v, secret) || strings.Contains(v, "?") || strings.Contains(v, "jscode2session") {
			t.Errorf("span 属性 %s = %q 带出了查询串或实际路径", a.Key, v)
		}
	}
	for _, k := range []string{"http.request.method", "server.address", "server.port", "url.template", "http.response.status_code"} {
		if !keys[k] {
			t.Errorf("span 缺少属性 %s", k)
		}
	}
}

// 状态码 ≥ 400、handle 返回错误（如 HTTP 200 里的业务错误码）、handle 接受了错误状态时，span 都标成错误。
func TestDo_MarksSpanError(t *testing.T) {
	for name, tc := range map[string]struct {
		status  int
		handle  func(*httpclient.Response) error
		wantErr bool
	}{
		"非 2xx，handle 为 nil": {http.StatusBadGateway, nil, true},
		"handle 报业务错误":       {http.StatusOK, func(*httpclient.Response) error { return errors.New("errcode 40029") }, true},
		"handle 把 404 当不存在":  {http.StatusNotFound, func(*httpclient.Response) error { return nil }, false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, rec := traced(t)
			c := newClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.status) }, httpclient.Config{})
			err := c.Do(ctx, httpclient.Request{Method: http.MethodGet, Template: "/x", Path: "/x"}, tc.handle)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v", err)
			}
			if spans := rec.Ended(); len(spans) != 1 || spans[0].Status().Code != codes.Error {
				t.Fatalf("span status = %+v, want Error", spans)
			}
		})
	}
}

// 网络错误的文字不带 URL（查询串里有 secret；底层连接错误里的主机名不敏感），带服务名和操作名。
func TestDo_ErrorHasNoURL(t *testing.T) {
	c := httpclient.MustNew(httpclient.Config{Service: "wechat", BaseURL: "http://127.0.0.1:1", Timeout: time.Second})
	err := c.Do(t.Context(), httpclient.Request{Method: http.MethodGet, Op: "exchange", Path: "/sns/oauth2", Query: url.Values{"secret": {secret}}}, nil)
	if err == nil || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "?") || !strings.HasPrefix(err.Error(), "wechat exchange:") {
		t.Fatalf("err = %v", err)
	}
}

func TestDo_BodyLimitAndTimeout(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(strings.Repeat("x", 11))) },
		httpclient.Config{MaxBodyBytes: 10})
	if err := c.Do(t.Context(), httpclient.Request{Method: http.MethodGet, Template: "/", Path: "/"}, func(*httpclient.Response) error { return nil }); !errors.Is(err, httpclient.ErrResponseTooLarge) {
		t.Errorf("超过上限：%v", err)
	}
	exact := newClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(strings.Repeat("x", 10))) },
		httpclient.Config{MaxBodyBytes: 10})
	if err := exact.Do(t.Context(), httpclient.Request{Method: http.MethodGet, Template: "/", Path: "/"}, nil); err != nil {
		t.Errorf("正好等于上限：%v", err)
	}
	slow := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(time.Second):
		case <-r.Context().Done():
		}
	}, httpclient.Config{Timeout: 50 * time.Millisecond})
	ctx, rec := traced(t)
	if err := slow.Do(ctx, httpclient.Request{Method: http.MethodGet, Template: "/", Path: "/"}, nil); err == nil {
		t.Fatal("超时应当报错")
	}
	if got := errorType(t, rec); got != "timeout" {
		t.Errorf("error.type = %q, want timeout", got)
	}
	// 调用方取消和网络故障是两回事。
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := slow.Do(cctx, httpclient.Request{Method: http.MethodGet, Template: "/", Path: "/"}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消：%v", err)
	}
	if got := errorType(t, rec); got != "canceled" {
		t.Errorf("error.type = %q, want canceled", got)
	}
}

// errorType 取最后一个结束的 span 的 error.type，属性必须存在。
func errorType(t *testing.T, rec *tracetest.SpanRecorder) string {
	t.Helper()
	spans := rec.Ended()
	if len(spans) == 0 {
		t.Fatal("没有 span")
	}
	for _, a := range spans[len(spans)-1].Attributes() {
		if a.Key == "error.type" {
			return a.Value.AsString()
		}
	}
	t.Fatal("span 缺少 error.type")
	return ""
}

// 请求体、请求头原样发出；Transport 可以替换（代理、出站指标、打桩）。
func TestDo_BodyHeaderAndTransport(t *testing.T) {
	var seen string
	rt := roundTrip(func(r *http.Request) (*http.Response, error) {
		b := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(b)
		seen = r.Method + " " + r.URL.String() + " " + r.Header.Get("Authorization") + " " + string(b)
		return &http.Response{StatusCode: 204, Body: http.NoBody, Header: http.Header{}}, nil
	})
	c := httpclient.MustNew(httpclient.Config{Service: "alipay", BaseURL: "https://openapi.alipay.com/", Transport: rt})
	req := httpclient.Request{Method: http.MethodPost, Op: "alipay.trade.close", Path: "/gateway.do", Query: url.Values{"a": {"1"}},
		Header: http.Header{"Authorization": {"sig"}}, Body: []byte("biz_content=x")}
	if err := c.Do(t.Context(), req, nil); err != nil {
		t.Fatal(err)
	}
	if seen != "POST https://openapi.alipay.com/gateway.do?a=1 sig biz_content=x" || req.Target() != "/gateway.do?a=1" {
		t.Errorf("请求 = %q", seen)
	}
	if _, err := httpclient.New(httpclient.Config{Service: "x", BaseURL: "/relative"}); err == nil {
		t.Error("相对地址应当报错")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// 默认不跟随重定向：3xx 原样交给 handle，签过名的请求不会被重发到别的地址；显式打开时才跟随。
func TestDo_Redirects(t *testing.T) {
	var hits int
	h := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, "/target", http.StatusFound)
			return
		}
		hits++
		_, _ = w.Write([]byte("target"))
	}
	req := httpclient.Request{Method: http.MethodGet, Template: "/moved", Path: "/moved"}
	var status int
	if err := newClient(t, h, httpclient.Config{}).Do(t.Context(), req, func(r *httpclient.Response) error {
		status = r.Status
		return nil
	}); err != nil || status != http.StatusFound || hits != 0 {
		t.Fatalf("默认不跟随：%d %d %v", status, hits, err)
	}
	if err := newClient(t, h, httpclient.Config{}).Do(t.Context(), req, nil); err == nil || !strings.Contains(err.Error(), "unexpected status 302") {
		t.Errorf("handle 为 nil 时 3xx 是错误：%v", err)
	}
	if err := newClient(t, h, httpclient.Config{FollowRedirects: true}).Do(t.Context(), req, nil); err != nil || hits != 1 {
		t.Fatalf("显式打开时跟随：%d %v", hits, err)
	}
}

// Request 不完整时不发请求：span 名和指标标签一定有意义、一定是低基数的。
func TestDo_ValidatesRequest(t *testing.T) {
	var hits int
	c := newClient(t, func(http.ResponseWriter, *http.Request) { hits++ }, httpclient.Config{})
	for name, req := range map[string]httpclient.Request{
		"没有方法":             {Template: "/x", Path: "/x"},
		"Op 和 Template 都空": {Method: http.MethodGet, Path: "/x"},
		"路径不以 / 开头":        {Method: http.MethodGet, Template: "/x", Path: "x"},
	} {
		if err := c.Do(t.Context(), req, nil); !errors.Is(err, httpclient.ErrInvalidRequest) {
			t.Errorf("%s：%v", name, err)
		}
	}
	if hits != 0 {
		t.Errorf("不完整的请求不应发出：%d", hits)
	}
}

// 请求头按值逐个添加：键名规范化，不和调用方共用切片。
func TestDo_HeaderCopied(t *testing.T) {
	var got http.Header
	c := newClient(t, func(_ http.ResponseWriter, r *http.Request) { got = r.Header }, httpclient.Config{})
	h := http.Header{"x-custom": {"a", "b"}}
	if err := c.Do(t.Context(), httpclient.Request{Method: http.MethodGet, Template: "/", Path: "/", Header: h}, nil); err != nil {
		t.Fatal(err)
	}
	if v := got.Values("X-Custom"); len(v) != 2 || v[0] != "a" || v[1] != "b" {
		t.Errorf("规范化后的请求头 = %v", got)
	}
	for k, v := range h {
		if k != "x-custom" || len(v) != 2 {
			t.Errorf("调用方的请求头被改动：%v", h)
		}
	}
}

// 所有错误都带 "<Service> <Op>:" 前缀，包括 handle 返回的；errors.Is 照常可用。
func TestDo_ErrorPrefix(t *testing.T) {
	sentinel := errors.New("errcode 40029")
	c := newClient(t, func(http.ResponseWriter, *http.Request) {}, httpclient.Config{})
	err := c.Do(t.Context(), httpclient.Request{Method: http.MethodGet, Op: "exchange", Path: "/"}, func(*httpclient.Response) error { return sentinel })
	if !errors.Is(err, sentinel) || err.Error() != "wechat exchange: errcode 40029" {
		t.Errorf("err = %v", err)
	}
}

// 每次调用一个耗时观测：标签是外部服务名、操作名、状态码和错误类别，查询串和实际路径不进标签。
func TestDo_Metrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	m, err := httpclient.NewMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := httpclient.NewMetrics(reg); err == nil {
		t.Error("同一个 Registry 只能注册一次")
	}
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusBadGateway)
		}
	}, httpclient.Config{Metrics: m})
	_ = c.Do(t.Context(), httpclient.Request{Method: http.MethodGet, Op: "query", Path: "/ok/123", Query: url.Values{"secret": {secret}}}, nil)
	_ = c.Do(t.Context(), httpclient.Request{Method: http.MethodGet, Op: "query", Path: "/fail"}, nil)
	_ = c.Do(t.Context(), httpclient.Request{Method: http.MethodGet, Op: "query", Path: "/"}, func(*httpclient.Response) error { return errors.New("bad") })
	want := map[string]bool{"wechat|query|200|": false, "wechat|query|502|502": false, "wechat|query|200|handle": false}
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != "http_client_request_duration_seconds" {
			continue
		}
		for _, metric := range f.GetMetric() {
			l := map[string]string{}
			for _, p := range metric.GetLabel() {
				l[p.GetName()] = p.GetValue()
				if strings.Contains(p.GetValue(), secret) || strings.Contains(p.GetValue(), "123") {
					t.Errorf("标签 %s = %q 带出了查询串或实际路径", p.GetName(), p.GetValue())
				}
			}
			key := l["peer"] + "|" + l["operation"] + "|" + l["status"] + "|" + l["error_type"]
			if _, ok := want[key]; !ok || metric.GetHistogram().GetSampleCount() != 1 {
				t.Errorf("多出的序列 %s（%d 次）", key, metric.GetHistogram().GetSampleCount())
			}
			want[key] = true
		}
	}
	for k, seen := range want {
		if !seen {
			t.Errorf("缺少序列 %s", k)
		}
	}
}

// codedError 是带错误码的业务错误，ErrorType 返回空串时退回默认的类别。
type codedError string

func (e codedError) Error() string     { return "code " + string(e) }
func (e codedError) ErrorType() string { return string(e) }

// handle 返回的错误带 ErrorType 时，error_type 取它的值（包括 4xx 上的业务错误码），告警可以排除已知的正常结果；
// 返回空串时退回状态码或 handle。span 照常标错。
func TestDo_HandleErrorType(t *testing.T) {
	reg := prometheus.NewRegistry()
	m, err := httpclient.NewMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, rec := traced(t)
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			w.WriteHeader(http.StatusNotFound)
		}
	}, httpclient.Config{Metrics: m})
	cases := []struct{ path, code, wantType string }{
		{"/missing", "ORDER_NOT_EXIST", "ORDER_NOT_EXIST"},
		{"/", "ACQ.TRADE_NOT_EXIST", "ACQ.TRADE_NOT_EXIST"},
		{"/missing", "", "404"},
		{"/", "", "handle"},
	}
	for _, tc := range cases {
		err := c.Do(ctx, httpclient.Request{Method: http.MethodGet, Op: "query", Path: tc.path}, func(*httpclient.Response) error {
			return codedError(tc.code)
		})
		var ce codedError
		if !errors.As(err, &ce) {
			t.Errorf("%s %q: err = %v", tc.path, tc.code, err)
		}
		if got := errorType(t, rec); got != tc.wantType {
			t.Errorf("%s %q: span error.type = %q, want %q", tc.path, tc.code, got, tc.wantType)
		}
	}
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range families {
		for _, metric := range f.GetMetric() {
			for _, p := range metric.GetLabel() {
				if p.GetName() == "error_type" {
					got[p.GetValue()] = true
				}
			}
		}
	}
	for _, tc := range cases {
		if !got[tc.wantType] {
			t.Errorf("缺少 error_type=%q 的序列，实际 %v", tc.wantType, got)
		}
	}
}

// Do 返回的错误带的类别就是这次调用记进指标和 span 的 error_type，调用方按它判断能否重试，不另做一套分类；
// 请求不完整时不记指标，也没有类别。
func TestDo_ErrorTypeMatchesMetric(t *testing.T) {
	slow := func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(time.Second):
		case <-r.Context().Done():
		}
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	cases := []struct {
		name   string
		h      http.HandlerFunc
		cfg    httpclient.Config
		ctx    context.Context
		req    httpclient.Request
		handle func(*httpclient.Response) error
		want   string
	}{
		{name: "timeout", h: slow, cfg: httpclient.Config{Timeout: 50 * time.Millisecond}, want: httpclient.ErrorTypeTimeout},
		{name: "canceled", h: slow, ctx: canceled, want: httpclient.ErrorTypeCanceled},
		{name: "response_too_large", h: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("xx")) },
			cfg: httpclient.Config{MaxBodyBytes: 1}, want: httpclient.ErrorTypeResponseTooLarge},
		{name: "status", h: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }, want: "502"},
		{name: "handle", h: func(http.ResponseWriter, *http.Request) {}, handle: func(*httpclient.Response) error { return errors.New("bad") },
			want: httpclient.ErrorTypeHandle},
		{name: "handle 自带类别", h: func(http.ResponseWriter, *http.Request) {},
			handle: func(*httpclient.Response) error { return codedError("ORDER_NOT_EXIST") }, want: "ORDER_NOT_EXIST"},
		{name: "build_request", h: func(http.ResponseWriter, *http.Request) {},
			req: httpclient.Request{Method: "BAD METHOD", Op: "x", Path: "/"}, want: httpclient.ErrorTypeBuildRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := prometheus.NewRegistry()
			m, err := httpclient.NewMetrics(reg)
			if err != nil {
				t.Fatal(err)
			}
			tc.cfg.Metrics = m
			c := newClient(t, tc.h, tc.cfg)
			ctx := tc.ctx
			if ctx == nil {
				ctx = t.Context()
			}
			req := tc.req
			if req.Method == "" {
				req = httpclient.Request{Method: http.MethodGet, Op: "x", Path: "/"}
			}
			err = c.Do(ctx, req, tc.handle)
			if got := httpclient.ErrorType(err); got != tc.want {
				t.Errorf("ErrorType = %q, want %q（err = %v）", got, tc.want, err)
			}
			if got := metricErrorTypes(t, reg); len(got) != 1 || got[0] != tc.want {
				t.Errorf("指标的 error_type = %v, want [%s]", got, tc.want)
			}
		})
	}

	transport := httpclient.MustNew(httpclient.Config{Service: "wechat", BaseURL: "http://127.0.0.1:1", Timeout: time.Second})
	if got := httpclient.ErrorType(transport.Do(t.Context(), httpclient.Request{Method: http.MethodGet, Op: "x", Path: "/"}, nil)); got != httpclient.ErrorTypeTransport {
		t.Errorf("连接失败的 ErrorType = %q", got)
	}

	reg := prometheus.NewRegistry()
	m, _ := httpclient.NewMetrics(reg)
	c := newClient(t, func(http.ResponseWriter, *http.Request) {}, httpclient.Config{Metrics: m})
	err := c.Do(t.Context(), httpclient.Request{Method: http.MethodGet, Path: "/"}, nil)
	if !errors.Is(err, httpclient.ErrInvalidRequest) || httpclient.ErrorType(err) != "" || len(metricErrorTypes(t, reg)) != 0 {
		t.Errorf("请求不完整：err = %v, ErrorType = %q", err, httpclient.ErrorType(err))
	}
	if httpclient.ErrorType(nil) != "" || httpclient.ErrorType(errors.New("x")) != "" {
		t.Error("不是 Do 返回的错误时 ErrorType 应为空")
	}
}

func metricErrorTypes(t *testing.T, reg *prometheus.Registry) []string {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range families {
		for _, metric := range f.GetMetric() {
			for _, p := range metric.GetLabel() {
				if p.GetName() == "error_type" {
					out = append(out, p.GetValue())
				}
			}
		}
	}
	return out
}

// 分桶延长到 300s：大模型生成这类 5–60s 的调用不落进 +Inf，分位数有真实值。
func TestMetrics_BucketsCoverLongCalls(t *testing.T) {
	reg := prometheus.NewRegistry()
	m, err := httpclient.NewMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	c := newClient(t, func(http.ResponseWriter, *http.Request) {}, httpclient.Config{Metrics: m})
	if err := c.Do(t.Context(), httpclient.Request{Method: http.MethodGet, Op: "x", Path: "/"}, nil); err != nil {
		t.Fatal(err)
	}
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var bounds []float64
	for _, f := range families {
		for _, metric := range f.GetMetric() {
			for _, b := range metric.GetHistogram().GetBucket() {
				bounds = append(bounds, b.GetUpperBound())
			}
		}
	}
	for _, want := range []float64{10, 60, 300} {
		if !slices.Contains(bounds, want) {
			t.Errorf("分桶 %v 缺少 %vs", bounds, want)
		}
	}
}
