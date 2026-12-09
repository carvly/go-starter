package jobs_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/events"
	"app.local/internal/modules/billing/jobs"
)

// Kind 是存量任务找 worker 的依据，改名会让队列里已有的任务永远没人消费。
func TestGrantRequestedKind_IsFrozen(t *testing.T) {
	if got := (events.GrantRequested{}).Kind(); got != "billing_grant_requested" {
		t.Fatalf("Kind() = %q, 不能修改，必须保持 billing_grant_requested", got)
	}
}

func TestUsageRecordedKind_IsFrozen(t *testing.T) {
	if got := (events.UsageRecorded{}).Kind(); got != "billing_usage_recorded" {
		t.Fatalf("Kind() = %q, 不能修改，必须保持 billing_usage_recorded", got)
	}
}

func TestEntitlementChangedKind_IsFrozen(t *testing.T) {
	if got := (events.EntitlementChanged{}).Kind(); got != "billing_entitlement_changed" {
		t.Fatalf("Kind() = %q, 不能修改，必须保持 billing_entitlement_changed", got)
	}
}

func TestJobKinds_AreFrozen(t *testing.T) {
	for got, want := range map[string]string{
		jobs.AllowanceArgs{}.Kind():           "billing_quota_allowance",
		jobs.EntitlementSweepArgs{}.Kind():    "billing_entitlement_sweep",
		jobs.CleanupArgs{}.Kind():             "billing_cleanup",
		jobs.OrderSweepArgs{}.Kind():          "billing_order_sweep",
		jobs.ChannelNotificationArgs{}.Kind(): "billing_channel_notification",
		jobs.OrderSyncArgs{}.Kind():           "billing_order_sync",
		jobs.RefundArgs{}.Kind():              "billing_refund",
		jobs.RefundSweepArgs{}.Kind():         "billing_refund_sweep",
		jobs.DeliverySweepArgs{}.Kind():       "billing_delivery_sweep",
		jobs.AwardRevokeArgs{}.Kind():         "billing_award_revoke",
		jobs.SubscriptionSyncArgs{}.Kind():    "billing_subscription_sync",
		jobs.SubscriptionSweepArgs{}.Kind():   "billing_subscription_sweep",
	} {
		if got != want {
			t.Errorf("Kind() = %q, want %q", got, want)
		}
	}
}

type listener struct {
	got []events.EntitlementChanged
	err error
}

func (l *listener) HandleEntitlementChanged(_ context.Context, e events.EntitlementChanged) error {
	l.got = append(l.got, e)
	return l.err
}

// 权益变化由 billing 编排：逐个调用登记的监听方，任一失败整体重试，后面的监听方在重试时再调。
func TestEntitlementChangedWorker(t *testing.T) {
	job := &river.Job[events.EntitlementChanged]{Args: events.EntitlementChanged{UserID: "u1", Type: "tier", Name: "plan", Level: 2, Version: 1}}
	if err := jobs.NewEntitlementChangedWorker(nil).Work(t.Context(), job); err != nil {
		t.Fatalf("没有监听方时也成功：%v", err)
	}
	boom := errors.New("boom")
	a, b := &listener{err: boom}, &listener{}
	w := jobs.NewEntitlementChangedWorker([]jobs.EntitlementListener{a, b})
	if err := w.Work(t.Context(), job); !errors.Is(err, boom) {
		t.Fatalf("Work() = %v, want boom", err)
	}
	if len(b.got) != 0 {
		t.Fatal("失败后不继续调用后面的监听方")
	}
	a.err = nil
	if err := w.Work(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if len(a.got) != 2 || len(b.got) != 1 || b.got[0].Version != 1 {
		t.Fatalf("重试后 a 收到 %d 次、b 收到 %d 次", len(a.got), len(b.got))
	}
}

// notificationLedger 只实现处理通知的两个方法，其它方法不会被调用。
type notificationLedger struct {
	jobs.Ledger
	err    error
	failed map[string]string
}

func (l *notificationLedger) HandleChannelNotification(context.Context, string) error { return l.err }

func (l *notificationLedger) FailChannelNotification(_ context.Context, id, reason string) error {
	l.failed[id] = reason
	return nil
}

// 每条通知最终落到 done 或 failed：最后一次执行仍然失败时，把最后的错误作为原因记为 failed。
func TestChannelNotificationWorker_FailsOnLastAttempt(t *testing.T) {
	l := &notificationLedger{err: errors.New("product gone"), failed: map[string]string{}}
	w := jobs.NewChannelNotificationWorker(l)
	job := func(attempt int) *river.Job[jobs.ChannelNotificationArgs] {
		return &river.Job[jobs.ChannelNotificationArgs]{
			JobRow: &rivertype.JobRow{Attempt: attempt, MaxAttempts: jobs.ChannelNotificationMaxAttempts},
			Args:   jobs.ChannelNotificationArgs{ID: "n1"},
		}
	}
	if err := w.Work(t.Context(), job(1)); !errors.Is(err, l.err) || len(l.failed) != 0 {
		t.Fatalf("还有重试机会时交给队列重试：%v %v", err, l.failed)
	}
	if err := w.Work(t.Context(), job(jobs.ChannelNotificationMaxAttempts)); err != nil || l.failed["n1"] != "product gone" {
		t.Fatalf("最后一次失败记为 failed：%v %v", err, l.failed)
	}
}

// 找不到订单的通知要等满 domain.NotificationOrphanTimeout 才记为 failed：重试次数用完之前，river 默认退避的累计等待
// （按抖动的下限算）必须超过它，否则会被"重试用完"提前记为 failed。
func TestChannelNotificationMaxAttempts_CoversOrphanTimeout(t *testing.T) {
	policy := &river.DefaultClientRetryPolicy{}
	var total time.Duration
	row := &rivertype.JobRow{}
	for range jobs.ChannelNotificationMaxAttempts - 1 {
		now := time.Now()
		total += time.Duration(float64(policy.NextRetry(row).Sub(now)) / 1.1)
		row.Errors = append(row.Errors, rivertype.AttemptError{})
	}
	if total < domain.NotificationOrphanTimeout {
		t.Fatalf("%d 次执行累计只退避 %s，不到 %s", jobs.ChannelNotificationMaxAttempts, total, domain.NotificationOrphanTimeout)
	}
}
