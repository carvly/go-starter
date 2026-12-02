package billing

import (
	"context"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"app.local/internal/platform/metrics"
)

type subscriptionMetrics struct {
	duration *prometheus.HistogramVec
}

func newSubscriptionMetrics(reg *prometheus.Registry, failures func(context.Context) (int, error)) (*subscriptionMetrics, error) {
	if reg == nil {
		return nil, nil
	}
	m := &subscriptionMetrics{duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "billing_subscription_sync_duration_seconds",
		Help:    "Duration and result of store subscription state transactions.",
		Buckets: prometheus.DefBuckets,
	}, []string{"channel", "status", "error_type", "sandbox"})}
	if err := reg.Register(m.duration); err != nil {
		return nil, err
	}
	if err := reg.Register(&subscriptionFailureCollector{failures: failures, desc: prometheus.NewDesc(
		"billing_subscription_sync_failures",
		"Current number of subscriptions whose latest synchronization failed.",
		nil, nil,
	)}); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *subscriptionMetrics) ObserveSubscriptionSync(ctx context.Context, channel, status, errorType string, sandbox bool, duration time.Duration) {
	if m == nil {
		return
	}
	metrics.ObserveWithTrace(ctx, m.duration.WithLabelValues(channel, status, errorType, strconv.FormatBool(sandbox)), duration.Seconds())
}

type subscriptionFailureCollector struct {
	failures func(context.Context) (int, error)
	desc     *prometheus.Desc
}

func (c *subscriptionFailureCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.desc
}

func (c *subscriptionFailureCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	count, err := c.failures(ctx)
	if err != nil {
		ch <- prometheus.NewInvalidMetric(c.desc, err)
		return
	}
	ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, float64(count))
}
