package llm_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"app.local/internal/platform/httpclient"
	"app.local/internal/platform/llm"
	"app.local/internal/platform/tracing"
)

// marker 是提示词里的特征串：它不能出现在错误、span 属性和指标标签里。
const marker = "PROMPT-MARKER-用户原文"

type fixture struct {
	client *llm.Client
	reg    *prometheus.Registry
	hits   *atomic.Int32
	bodies chan map[string]any
	auth   chan string
}

func newFixture(t *testing.T, h http.HandlerFunc) fixture {
	t.Helper()
	f := fixture{reg: prometheus.NewRegistry(), hits: &atomic.Int32{}, bodies: make(chan map[string]any, 8), auth: make(chan string, 8)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		if r.URL.Path != "/api/v3/chat/completions" || r.Method != http.MethodPost {
			t.Errorf("请求 = %s %s", r.Method, r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		f.bodies <- body
		f.auth <- r.Header.Get("Authorization")
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	hm, err := httpclient.NewMetrics(f.reg)
	if err != nil {
		t.Fatal(err)
	}
	lm, err := llm.NewMetrics(f.reg)
	if err != nil {
		t.Fatal(err)
	}
	f.client, err = llm.New(llm.Config{BaseURL: srv.URL + "/api/v3", APIKey: "sk-test", HTTPMetrics: hm, Metrics: lm})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func deadline(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func request() llm.Request {
	return llm.Request{Model: "ep-test", Messages: []llm.Message{{Role: "system", Content: "你是助手"}, {Role: "user", Content: marker}}}
}

// labels 返回指标 name 的全部序列的标签。
func labels(t *testing.T, reg *prometheus.Registry, name string) []map[string]string {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]string
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.GetMetric() {
			l := map[string]string{}
			for _, p := range m.GetLabel() {
				l[p.GetName()] = p.GetValue()
			}
			out = append(out, l)
		}
	}
	return out
}

func tokens(t *testing.T, reg *prometheus.Registry) map[string]float64 {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]float64{}
	for _, f := range families {
		if f.GetName() != "llm_tokens_total" {
			continue
		}
		for _, m := range f.GetMetric() {
			l := map[string]string{}
			for _, p := range m.GetLabel() {
				l[p.GetName()] = p.GetValue()
			}
			if len(l) != 2 {
				t.Errorf("llm_tokens_total 的标签 = %v，只能有 model、type", l)
			}
			out[l["model"]+"|"+l["type"]] = m.GetCounter().GetValue()
		}
	}
	return out
}

// 请求体是 OpenAI Chat Completions 格式；没设的可选字段不发送；带 Bearer 鉴权；成功时返回第一个候选和用量。
func TestChat_RequestAndSuccess(t *testing.T) {
	f := newFixture(t, reply(200, `{"id":"chatcmpl-1","model":"doubao-x","choices":[{"message":{"role":"assistant","content":"你好"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":3}}`))
	resp, err := f.client.Chat(deadline(t), request())
	if err != nil {
		t.Fatal(err)
	}
	if resp.ID != "chatcmpl-1" || resp.Model != "doubao-x" || resp.Text != "你好" || *resp.PromptTokens != 12 || *resp.CompletionTokens != 3 {
		t.Errorf("resp = %+v", resp)
	}
	body := <-f.bodies
	if body["model"] != "ep-test" || len(body["messages"].([]any)) != 2 {
		t.Errorf("body = %v", body)
	}
	for _, k := range []string{"temperature", "max_tokens", "response_format", "n", "stream"} {
		if _, ok := body[k]; ok {
			t.Errorf("没设置时不应发送 %s：%v", k, body)
		}
	}
	if got := <-f.auth; got != "Bearer sk-test" {
		t.Errorf("Authorization = %q", got)
	}
	if got := tokens(t, f.reg); got["ep-test|prompt"] != 12 || got["ep-test|completion"] != 3 || len(got) != 2 {
		t.Errorf("tokens = %v", got)
	}

	zero := 0.0
	req := request()
	req.Temperature, req.MaxTokens, req.JSON = &zero, 100, true
	if _, err := f.client.Chat(deadline(t), req); err != nil {
		t.Fatal(err)
	}
	body = <-f.bodies
	if body["temperature"] != 0.0 || body["max_tokens"] != 100.0 || body["response_format"].(map[string]any)["type"] != "json_object" {
		t.Errorf("body = %v", body)
	}
}

// 服务商没返回用量时 token 计数不变，返回的用量为 nil。
func TestChat_NoUsage(t *testing.T) {
	f := newFixture(t, reply(200, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
	resp, err := f.client.Chat(deadline(t), request())
	if err != nil || resp.PromptTokens != nil || resp.CompletionTokens != nil {
		t.Fatalf("resp = %+v, err = %v", resp, err)
	}
	if got := tokens(t, f.reg); len(got) != 0 {
		t.Errorf("tokens = %v", got)
	}
}

// ctx 没有截止时间、请求不完整时不发请求、不记指标、没有类别，不可重试。
func TestChat_CallerDefects(t *testing.T) {
	f := newFixture(t, reply(200, `{}`))
	nan := func() *float64 { v := 0.0; v /= v; return &v }()
	cases := map[string]struct {
		ctx  context.Context
		req  llm.Request
		want error
	}{
		"没有截止时间":       {t.Context(), request(), llm.ErrNoDeadline},
		"没有模型":         {deadline(t), llm.Request{Messages: request().Messages}, llm.ErrInvalidRequest},
		"没有消息":         {deadline(t), llm.Request{Model: "m"}, llm.ErrInvalidRequest},
		"角色不认识":        {deadline(t), llm.Request{Model: "m", Messages: []llm.Message{{Role: "tool", Content: "x"}}}, llm.ErrInvalidRequest},
		"MaxTokens 为负": {deadline(t), llm.Request{Model: "m", Messages: request().Messages, MaxTokens: -1}, llm.ErrInvalidRequest},
		"温度不是有限数":      {deadline(t), llm.Request{Model: "m", Messages: request().Messages, Temperature: nan}, llm.ErrInvalidRequest},
	}
	for name, tc := range cases {
		_, err := f.client.Chat(tc.ctx, tc.req)
		if !errors.Is(err, tc.want) || httpclient.ErrorType(err) != "" || llm.Retryable(err) {
			t.Errorf("%s：err = %v, ErrorType = %q", name, err, httpclient.ErrorType(err))
		}
	}
	if f.hits.Load() != 0 || len(labels(t, f.reg, "http_client_request_duration_seconds")) != 0 {
		t.Errorf("调用方缺陷不应发请求、记指标：hits = %d", f.hits.Load())
	}
}

// 状态码和 finish_reason 按固定集合映射；错误的类别就是指标的 error_type；只有 stop 且文本非空才返回文本。
func TestChat_ErrorTypes(t *testing.T) {
	finish := func(reason, content string) string {
		return `{"choices":[{"message":{"content":"` + content + `"},"finish_reason":"` + reason + `"}],"usage":{"prompt_tokens":5,"completion_tokens":7}}`
	}
	cases := []struct {
		name      string
		h         http.HandlerFunc
		want      string
		retryable bool
	}{
		{"429", reply(429, `{"error":{"code":"RateLimitExceeded","message":"`+marker+`"}}`), llm.ErrorTypeRateLimited, true},
		{"500", reply(500, `oops`), llm.ErrorTypeServer, true},
		{"503", reply(503, `{}`), llm.ErrorTypeServer, true},
		{"401", reply(401, `{}`), llm.ErrorTypeAuth, false},
		{"403", reply(403, `{}`), llm.ErrorTypeAuth, false},
		{"400", reply(400, `{"error":{"code":"InvalidParameter","message":"`+marker+`"}}`), llm.ErrorTypeBadRequest, false},
		{"404", reply(404, `{"error":{"code":404}}`), llm.ErrorTypeBadRequest, false},
		{"302", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) }, llm.ErrorTypeBadRequest, false},
		{"length", reply(200, finish("length", marker)), llm.ErrorTypeTruncated, false},
		{"content_filter", reply(200, finish("content_filter", marker)), llm.ErrorTypeContentFilter, false},
		{"未知 finish_reason", reply(200, finish("sensitive", marker)), llm.ErrorTypeUnexpectedFinish, false},
		{"finish_reason 为空", reply(200, finish("", marker)), llm.ErrorTypeUnexpectedFinish, false},
		{"没有候选", reply(200, `{"choices":[]}`), llm.ErrorTypeEmpty, true},
		{"stop 但文本为空", reply(200, finish("stop", "  ")), llm.ErrorTypeEmpty, true},
		{"不是 JSON", reply(200, `<html>`), llm.ErrorTypeDecode, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, tc.h)
			resp, err := f.client.Chat(deadline(t), request())
			if err == nil || resp.Text != "" {
				t.Fatalf("应当报错且不返回文本：resp = %+v, err = %v", resp, err)
			}
			if got := httpclient.ErrorType(err); got != tc.want {
				t.Errorf("ErrorType = %q, want %q（err = %v）", got, tc.want, err)
			}
			if got := labels(t, f.reg, "http_client_request_duration_seconds"); len(got) != 1 || got[0]["error_type"] != tc.want ||
				got[0]["peer"] != "llm" || got[0]["operation"] != "chat" {
				t.Errorf("出站指标 = %v", got)
			}
			if llm.Retryable(err) != tc.retryable {
				t.Errorf("Retryable = %v, want %v", llm.Retryable(err), tc.retryable)
			}
		})
	}
}

// 被截断、被拦截的应答同样计费，用量照记。
func TestChat_TokensCountedOnRejectedFinish(t *testing.T) {
	f := newFixture(t, reply(200, `{"choices":[{"message":{"content":"x"},"finish_reason":"length"}],"usage":{"prompt_tokens":5,"completion_tokens":7}}`))
	if _, err := f.client.Chat(deadline(t), request()); httpclient.ErrorType(err) != llm.ErrorTypeTruncated {
		t.Fatalf("err = %v", err)
	}
	if got := tokens(t, f.reg); got["ep-test|prompt"] != 5 || got["ep-test|completion"] != 7 {
		t.Errorf("tokens = %v", got)
	}
}

// 服务商在错误说明、错误码、finish_reason 里回显输入时，错误信息里也不出现提示词；形如标识符的错误码保留，便于排查。
func TestChat_ErrorsDoNotLeakPrompt(t *testing.T) {
	cases := map[string]struct {
		h    http.HandlerFunc
		keep string
	}{
		"错误说明回显":           {reply(400, `{"error":{"code":"InvalidParameter","message":"bad input: `+marker+`"}}`), "InvalidParameter"},
		"错误码回显":            {reply(400, `{"error":{"code":"`+marker+`"}}`), ""},
		"数字错误码":            {reply(400, `{"error":{"code":1301}}`), "1301"},
		"finish_reason 回显": {reply(200, `{"choices":[{"message":{"content":"`+marker+`"},"finish_reason":"`+marker+`"}]}`), ""},
		"finish_reason 保留": {reply(200, `{"choices":[{"message":{"content":"x"},"finish_reason":"sensitive"}]}`), "sensitive"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec := tracetest.NewSpanRecorder()
			ctx, parent := tracing.NewWithProcessor(rec).Tracer("test").Start(deadline(t), "job")
			f := newFixture(t, tc.h)
			_, err := f.client.Chat(ctx, request())
			parent.End()
			if err == nil || strings.Contains(err.Error(), "MARKER") || strings.Contains(err.Error(), "用户原文") {
				t.Fatalf("err = %v", err)
			}
			if tc.keep != "" && !strings.Contains(err.Error(), tc.keep) {
				t.Errorf("应保留形如标识符的值 %q：%v", tc.keep, err)
			}
			for _, s := range rec.Ended() {
				for _, a := range s.Attributes() {
					if strings.Contains(a.Value.String(), "MARKER") {
						t.Errorf("span 属性 %s 带出了提示词", a.Key)
					}
				}
			}
			for _, l := range labels(t, f.reg, "http_client_request_duration_seconds") {
				for k, v := range l {
					if strings.Contains(v, "MARKER") {
						t.Errorf("指标标签 %s 带出了提示词", k)
					}
				}
			}
		})
	}
}

// 时限只认调用方的 ctx：截止时间到达时返回 timeout，可重试；兜底上限不先于它生效。
func TestChat_DeadlineFromContext(t *testing.T) {
	f := newFixture(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := f.client.Chat(ctx, request())
	if httpclient.ErrorType(err) != httpclient.ErrorTypeTimeout || !errors.Is(err, context.DeadlineExceeded) || !llm.Retryable(err) {
		t.Fatalf("err = %v, ErrorType = %q", err, httpclient.ErrorType(err))
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("等了 %s，ctx 截止时间没有生效", d)
	}

	// 截止时间远大于 httpclient 的默认 10s 时，客户端不能先掐断：桩在 10s 之后才可能应答，这里用一个
	// 拦截 Transport 读出实际生效的截止时间。
	var got time.Time
	c, err := llm.New(llm.Config{BaseURL: "https://llm.example.com/v1", APIKey: "k", Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		got, _ = r.Context().Deadline()
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)), Header: http.Header{}}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	long, cancelLong := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancelLong()
	want, _ := long.Deadline()
	if _, err := c.Chat(long, request()); err != nil {
		t.Fatal(err)
	}
	if got.Before(want.Add(-time.Second)) {
		t.Errorf("实际截止时间 %s 早于 ctx 的 %s：兜底上限先生效了", got, want)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNew_Validates(t *testing.T) {
	if _, err := llm.New(llm.Config{BaseURL: "https://x.example.com", APIKey: ""}); err == nil {
		t.Error("没有密钥应当报错")
	}
	if _, err := llm.New(llm.Config{BaseURL: "/relative", APIKey: "k"}); err == nil {
		t.Error("相对地址应当报错")
	}
	reg := prometheus.NewRegistry()
	if _, err := llm.NewMetrics(reg); err != nil {
		t.Fatal(err)
	}
	if _, err := llm.NewMetrics(reg); err == nil {
		t.Error("同一个 Registry 只能注册一次")
	}
}
