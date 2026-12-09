// Package jobs 是 billing 的 river 适配层：用量扣减、权益变化的编排、渠道通知的处理、查单与关单、周期额度发放、
// 权益快照到期、每日清理。
// 业务规则都在 domain.Service 里，这里只做参数转换。
package jobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/riverqueue/river"

	"app.local/internal/kit/logctx"
	"app.local/internal/modules/billing/events"
)

// Ledger 由 domain.Service 实现。
type Ledger interface {
	RecordUsage(ctx context.Context, e events.UsageRecorded) error
	HandleGrantRequested(ctx context.Context, e events.GrantRequested) error
	IssueDueAllowances(ctx context.Context) (int, error)
	RefreshDueEntitlements(ctx context.Context) (int, error)
	SweepDeletedUsers(ctx context.Context) (int, error)
	HandleChannelNotification(ctx context.Context, id string) error
	FailChannelNotification(ctx context.Context, id, reason string) error
	SyncOrder(ctx context.Context, orderID string) error
	CloseExpiredOrders(ctx context.Context) (int, error)
	PurgeChannelNotifications(ctx context.Context) (int, error)
	ProcessRefund(ctx context.Context, id string) error
	SyncDueRefunds(ctx context.Context) (int, error)
	ConfirmDueDeliveries(ctx context.Context) (int, error)
	SyncSubscription(ctx context.Context, subscriptionID string) error
	SyncDueSubscriptions(ctx context.Context) (int, error)
	RevokeAwardFromBatch(ctx context.Context, awardID, batchID, staffID, reason string) error
}

// UsageRecordedWorker 消费业务模块上报的用量（入站事件），按 usage_id 幂等扣减。
type UsageRecordedWorker struct {
	river.WorkerDefaults[events.UsageRecorded]
	ledger Ledger
}

func NewUsageRecordedWorker(l Ledger) *UsageRecordedWorker { return &UsageRecordedWorker{ledger: l} }

func (w *UsageRecordedWorker) Work(ctx context.Context, job *river.Job[events.UsageRecorded]) error {
	return w.ledger.RecordUsage(logctx.WithUserID(ctx, job.Args.UserID), job.Args)
}

// GrantRequestedWorker 消费业务模块请求的发放（入站事件），按 grant_id 幂等。
type GrantRequestedWorker struct {
	river.WorkerDefaults[events.GrantRequested]
	ledger Ledger
}

func NewGrantRequestedWorker(l Ledger) *GrantRequestedWorker { return &GrantRequestedWorker{ledger: l} }

func (w *GrantRequestedWorker) Work(ctx context.Context, job *river.Job[events.GrantRequested]) error {
	return w.ledger.HandleGrantRequested(logctx.WithUserID(ctx, job.Args.UserID), job.Args)
}

// EntitlementListener 由需要在权益变化时做事的模块实现，组合根用 billing.Module.AddEntitlementListener 登记。
type EntitlementListener interface {
	HandleEntitlementChanged(ctx context.Context, e events.EntitlementChanged) error
}

// EntitlementChangedWorker 消费 billing 自己发布的权益变化，逐个调用组合根登记的监听方：一个事件牵动多个模块各自的
// 处理，由发布方编排。任一失败返回错误，整体重试，所以监听方必须幂等。
type EntitlementChangedWorker struct {
	river.WorkerDefaults[events.EntitlementChanged]
	listeners []EntitlementListener
}

func NewEntitlementChangedWorker(listeners []EntitlementListener) *EntitlementChangedWorker {
	return &EntitlementChangedWorker{listeners: listeners}
}

func (w *EntitlementChangedWorker) Work(ctx context.Context, job *river.Job[events.EntitlementChanged]) error {
	ctx = logctx.WithUserID(ctx, job.Args.UserID)
	for _, l := range w.listeners {
		if err := l.HandleEntitlementChanged(ctx, job.Args); err != nil {
			return err
		}
	}
	return nil
}

// ChannelNotificationArgs 处理收件箱里的一条渠道通知，由接收通知的请求在落库的同一个事务里入队。
type ChannelNotificationArgs struct {
	// ID 是收件箱那一行的 ID（ChannelNotification.ID），不是渠道给的通知 ID。
	ID string `json:"id"`
}

func (ChannelNotificationArgs) Kind() string { return "billing_channel_notification" }

// ChannelNotificationMaxAttempts 是处理一条通知最多执行几次。按 river 的默认退避（第 n 次失败后约 n⁴ 秒），15 次累计
// 约 35 小时，覆盖 domain.NotificationOrphanTimeout（找不到订单时等多久），由测试检查。
const ChannelNotificationMaxAttempts = 15

func (ChannelNotificationArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: ChannelNotificationMaxAttempts}
}

type ChannelNotificationWorker struct {
	river.WorkerDefaults[ChannelNotificationArgs]
	ledger Ledger
}

func NewChannelNotificationWorker(l Ledger) *ChannelNotificationWorker {
	return &ChannelNotificationWorker{ledger: l}
}

// Work 在最后一次执行仍然失败时，把最后的错误作为原因记为 failed，不让通知停在 pending：持续性的错误（依赖一直不可用、
// 代码缺陷）也进人工处理。
func (w *ChannelNotificationWorker) Work(ctx context.Context, job *river.Job[ChannelNotificationArgs]) error {
	err := w.ledger.HandleChannelNotification(ctx, job.Args.ID)
	if err == nil || job.Attempt < job.MaxAttempts {
		return err
	}
	if failErr := w.ledger.FailChannelNotification(ctx, job.Args.ID, err.Error()); failErr != nil {
		return errors.Join(err, failErr)
	}
	return nil
}

// OrderSyncArgs 对一笔 pending 订单查一次单，客户端轮询订单时入队。
type OrderSyncArgs struct {
	OrderID string `json:"order_id"`
}

func (OrderSyncArgs) Kind() string { return "billing_order_sync" }

// InsertOpts：客户端每隔几秒轮询一次，同一订单 30 秒内只查一次；查单失败少量重试，之后交给关单扫描。
func (OrderSyncArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 30 * time.Second}}
}

type OrderSyncWorker struct {
	river.WorkerDefaults[OrderSyncArgs]
	ledger Ledger
}

func NewOrderSyncWorker(l Ledger) *OrderSyncWorker { return &OrderSyncWorker{ledger: l} }

func (w *OrderSyncWorker) Work(ctx context.Context, job *river.Job[OrderSyncArgs]) error {
	return w.ledger.SyncOrder(ctx, job.Args.OrderID)
}

// RefundArgs 向渠道发起或对齐一笔退款：发起退款、退款通知里没有完整结果、定时对齐时入队。
type RefundArgs struct {
	RefundID string `json:"refund_id"`
}

func (RefundArgs) Kind() string { return "billing_refund" }

// InsertOpts：同一退款 30 秒内只入队一次；渠道暂时不可用时按默认退避重试，重试用完后由 billing_refund_sweep 每 5 分钟
// 再入队。退款单号不变，重试不会重复退款。
func (RefundArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 10, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 30 * time.Second}}
}

type RefundWorker struct {
	river.WorkerDefaults[RefundArgs]
	ledger Ledger
}

func NewRefundWorker(l Ledger) *RefundWorker { return &RefundWorker{ledger: l} }

func (w *RefundWorker) Work(ctx context.Context, job *river.Job[RefundArgs]) error {
	return w.ledger.ProcessRefund(ctx, job.Args.RefundID)
}

// RefundSweepArgs 每 5 分钟把还没有结果（pending、abnormal）的退款入队对齐。
type RefundSweepArgs struct{}

func (RefundSweepArgs) Kind() string { return "billing_refund_sweep" }

type RefundSweepWorker struct {
	river.WorkerDefaults[RefundSweepArgs]
	ledger Ledger
}

func NewRefundSweepWorker(l Ledger) *RefundSweepWorker { return &RefundSweepWorker{ledger: l} }

func (w *RefundSweepWorker) Work(ctx context.Context, _ *river.Job[RefundSweepArgs]) error {
	n, err := w.ledger.SyncDueRefunds(ctx)
	if n > 0 {
		logctx.From(ctx).InfoContext(ctx, "billing: re-enqueued unsettled refunds", slog.Int("refunds", n))
	}
	return err
}

// OrderSweepArgs 每分钟处理过期的 pending 订单：查单，已支付的入账，其余在渠道关单后关闭。
type OrderSweepArgs struct{}

func (OrderSweepArgs) Kind() string { return "billing_order_sweep" }

type OrderSweepWorker struct {
	river.WorkerDefaults[OrderSweepArgs]
	ledger Ledger
}

func NewOrderSweepWorker(l Ledger) *OrderSweepWorker { return &OrderSweepWorker{ledger: l} }

func (w *OrderSweepWorker) Work(ctx context.Context, _ *river.Job[OrderSweepArgs]) error {
	n, err := w.ledger.CloseExpiredOrders(ctx)
	if n > 0 {
		logctx.From(ctx).InfoContext(ctx, "billing: settled expired orders", slog.Int("orders", n))
	}
	return err
}

// DeliverySweepArgs 每 5 分钟向渠道补做确认发货：发放了权益、渠道要求确认发货而还没确认的订单（推送应答丢失、入账来自
// 查单、确认失败）。
type DeliverySweepArgs struct{}

func (DeliverySweepArgs) Kind() string { return "billing_delivery_sweep" }

type DeliverySweepWorker struct {
	river.WorkerDefaults[DeliverySweepArgs]
	ledger Ledger
}

func NewDeliverySweepWorker(l Ledger) *DeliverySweepWorker { return &DeliverySweepWorker{ledger: l} }

func (w *DeliverySweepWorker) Work(ctx context.Context, _ *river.Job[DeliverySweepArgs]) error {
	n, err := w.ledger.ConfirmDueDeliveries(ctx)
	if n > 0 {
		logctx.From(ctx).InfoContext(ctx, "billing: confirmed deliveries to channels", slog.Int("orders", n))
	}
	return err
}

// AllowanceArgs 每 10 分钟发放到期的周期额度。
type AllowanceArgs struct{}

func (AllowanceArgs) Kind() string { return "billing_quota_allowance" }

type AllowanceWorker struct {
	river.WorkerDefaults[AllowanceArgs]
	ledger Ledger
}

func NewAllowanceWorker(l Ledger) *AllowanceWorker { return &AllowanceWorker{ledger: l} }

func (w *AllowanceWorker) Work(ctx context.Context, _ *river.Job[AllowanceArgs]) error {
	n, err := w.ledger.IssueDueAllowances(ctx)
	if n > 0 {
		logctx.From(ctx).InfoContext(ctx, "billing: issued quota periods", slog.Int("allowances", n))
	}
	return err
}

// EntitlementSweepArgs 每分钟重新计算 valid_until 已到的权益快照（月卡到期等只因时间流逝的变化）。
type EntitlementSweepArgs struct{}

func (EntitlementSweepArgs) Kind() string { return "billing_entitlement_sweep" }

type EntitlementSweepWorker struct {
	river.WorkerDefaults[EntitlementSweepArgs]
	ledger Ledger
}

func NewEntitlementSweepWorker(l Ledger) *EntitlementSweepWorker {
	return &EntitlementSweepWorker{ledger: l}
}

func (w *EntitlementSweepWorker) Work(ctx context.Context, _ *river.Job[EntitlementSweepArgs]) error {
	n, err := w.ledger.RefreshDueEntitlements(ctx)
	if n > 0 {
		logctx.From(ctx).InfoContext(ctx, "billing: refreshed due entitlements", slog.Int("states", n))
	}
	return err
}

// CleanupArgs 每天清理：清扫已注销用户的权益和额度数据（补偿注销事件的遗漏），删除处理完 180 天的渠道通知。
type CleanupArgs struct{}

func (CleanupArgs) Kind() string { return "billing_cleanup" }

type CleanupWorker struct {
	river.WorkerDefaults[CleanupArgs]
	ledger Ledger
}

func NewCleanupWorker(l Ledger) *CleanupWorker { return &CleanupWorker{ledger: l} }

func (w *CleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	_, err := w.ledger.SweepDeletedUsers(ctx)
	n, purgeErr := w.ledger.PurgeChannelNotifications(ctx)
	if n > 0 {
		logctx.From(ctx).InfoContext(ctx, "billing: purged channel notifications", slog.Int("events", n))
	}
	return errors.Join(err, purgeErr)
}
