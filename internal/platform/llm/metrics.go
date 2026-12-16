package llm

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Metrics 是 token 用量，进程里只构造一个（注册进进程的 Registry），经组合根传给客户端：
//
//	llm_tokens_total{model, type}
//
// model 是请求里的模型名（取值由运维配置的模型决定，基数有限），type 是 prompt / completion。服务商没返回用量时不记；
// 被截断、被拦截的应答同样计费，照记。出站耗时和错误看 httpclient 的 http_client_request_duration_seconds{peer="llm"}。
type Metrics struct {
	tokens *prometheus.CounterVec
}

// NewMetrics 构造并注册 token 用量指标；同一个 Registry 只能注册一次。
func NewMetrics(reg prometheus.Registerer) (*Metrics, error) {
	m := &Metrics{tokens: prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "llm_tokens_total",
		Help: "Tokens consumed by LLM chat completions, as reported by the provider.",
	}, []string{"model", "type"})}
	if err := reg.Register(m.tokens); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Metrics) add(model string, prompt, completion int64) {
	if m == nil {
		return
	}
	// 计数器只能增加，服务商返回负数时跳过。
	if prompt >= 0 {
		m.tokens.WithLabelValues(model, "prompt").Add(float64(prompt))
	}
	if completion >= 0 {
		m.tokens.WithLabelValues(model, "completion").Add(float64(completion))
	}
}
