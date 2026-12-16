package httpclient

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"app.local/internal/platform/metrics"
)

// Metrics 是出站调用的指标，进程里只构造一个（注册进进程的 Registry），经组合根传给各个客户端：
//
//	http_client_request_duration_seconds{peer, operation, status, error_type}
//
// _count 就是调用数，错误率按 error_type 非空算，业务上的预期结果（如付款前查单的 ORDER_NOT_EXIST、ACQ.TRADE_NOT_EXIST）
// 在告警规则里按 error_type 排除。peer 是 Config.Service（外部服务名，不用 server、service：这两个名字
// 已经表示我方的端口和进程），operation 与 span 名里的操作名相同，status 是 HTTP 状态码（没有应答时为空），error_type
// 与 span 的 error.type 同值（成功时为空）。都是低基数的：订单号、用户、查询参数不进标签。分桶见 durationBuckets。
type Metrics struct {
	duration *prometheus.HistogramVec
}

// durationBuckets 是出站耗时的分桶：prometheus.DefBuckets（到 10s）之上延长到 300s。大模型生成这类调用常要 5–60s，
// 只到 10s 时它们全部落进 +Inf，分位数被压在 10s。所有外部服务共用一份分桶。
var durationBuckets = slices.Concat(prometheus.DefBuckets, []float64{20, 30, 60, 120, 300})

// NewMetrics 构造并注册出站指标；同一个 Registry 只能注册一次。
func NewMetrics(reg prometheus.Registerer) (*Metrics, error) {
	m := &Metrics{duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "http_client_request_duration_seconds",
		Help:    "Duration of outbound HTTP requests to external services.",
		Buckets: durationBuckets,
	}, []string{"peer", "operation", "status", "error_type"})}
	if err := reg.Register(m.duration); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Metrics) observe(ctx context.Context, peer, op string, status int, errType string, d time.Duration) {
	if m == nil {
		return
	}
	s := ""
	if status != 0 {
		s = strconv.Itoa(status)
	}
	metrics.ObserveWithTrace(ctx, m.duration.WithLabelValues(peer, op, s, errType), d.Seconds())
}
