package billing

import (
	"context"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func TestSubscriptionMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	m, err := newSubscriptionMetrics(reg, func(context.Context) (int, error) { return 3, nil })
	if err != nil {
		t.Fatal(err)
	}
	m.ObserveSubscriptionSync(t.Context(), "apple", "success", "", true, 25*time.Millisecond)
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var histogram, gauge bool
	for _, family := range families {
		switch family.GetName() {
		case "billing_subscription_sync_duration_seconds":
			histogram = true
			metric := family.Metric[0]
			if metric.Histogram.GetSampleCount() != 1 || len(metric.Label) != 4 {
				t.Fatalf("订阅对齐指标：%+v", metric)
			}
			labels := map[string]string{}
			for _, label := range metric.Label {
				labels[label.GetName()] = label.GetValue()
			}
			if labels["channel"] != "apple" || labels["status"] != "success" || labels["error_type"] != "" || labels["sandbox"] != "true" {
				t.Fatalf("订阅对齐标签：%v", labels)
			}
		case "billing_subscription_sync_failures":
			gauge = true
			if got := family.Metric[0].Gauge.GetValue(); got != 3 {
				t.Fatalf("当前同步失败数：%v", got)
			}
		}
	}
	if !histogram || !gauge {
		t.Fatalf("指标未完整注册：histogram=%v gauge=%v", histogram, gauge)
	}
}
