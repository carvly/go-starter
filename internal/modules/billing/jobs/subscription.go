package jobs

import (
	"context"
	"log/slog"
	"time"

	"github.com/riverqueue/river"

	"app.local/internal/kit/logctx"
)

// SubscriptionSyncArgs 对一个商店订阅链查询一次当前状态和一页交易历史。
type SubscriptionSyncArgs struct {
	SubscriptionID string `json:"subscription_id"`
}

func (SubscriptionSyncArgs) Kind() string { return "billing_subscription_sync" }

func (SubscriptionSyncArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 15, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 30 * time.Second}}
}

// SubscriptionSweepArgs 入队所有到期的订阅补漏同步。
type SubscriptionSweepArgs struct{}

func (SubscriptionSweepArgs) Kind() string { return "billing_subscription_sweep" }

type SubscriptionSyncWorker struct {
	river.WorkerDefaults[SubscriptionSyncArgs]
	ledger Ledger
}

func NewSubscriptionSyncWorker(l Ledger) *SubscriptionSyncWorker {
	return &SubscriptionSyncWorker{ledger: l}
}

func (w *SubscriptionSyncWorker) Work(ctx context.Context, job *river.Job[SubscriptionSyncArgs]) error {
	return w.ledger.SyncSubscription(ctx, job.Args.SubscriptionID)
}

type SubscriptionSweepWorker struct {
	river.WorkerDefaults[SubscriptionSweepArgs]
	ledger Ledger
}

func NewSubscriptionSweepWorker(l Ledger) *SubscriptionSweepWorker {
	return &SubscriptionSweepWorker{ledger: l}
}

func (w *SubscriptionSweepWorker) Work(ctx context.Context, _ *river.Job[SubscriptionSweepArgs]) error {
	n, err := w.ledger.SyncDueSubscriptions(ctx)
	if n > 0 {
		logctx.From(ctx).InfoContext(ctx, "billing: enqueued subscription syncs", slog.Int("subscriptions", n))
	}
	return err
}
