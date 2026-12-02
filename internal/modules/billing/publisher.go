package billing

import (
	"context"

	"app.local/internal/modules/billing/events"
	"app.local/internal/modules/billing/jobs"
	"app.local/internal/platform/queue"
)

// publisher 用 queue.Inserter 实现 domain.Publisher，必须在写入相关数据的事务里调用。
type publisher struct {
	q *queue.Inserter
}

func (p publisher) PublishEntitlementChanged(ctx context.Context, evt events.EntitlementChanged) error {
	return p.q.InsertTx(ctx, evt)
}

func (p publisher) EnqueueChannelNotification(ctx context.Context, id string) error {
	return p.q.InsertTx(ctx, jobs.ChannelNotificationArgs{ID: id})
}

func (p publisher) EnqueueOrderSync(ctx context.Context, orderID string) error {
	return p.q.InsertTx(ctx, jobs.OrderSyncArgs{OrderID: orderID})
}

func (p publisher) EnqueueRefund(ctx context.Context, refundID string) error {
	return p.q.InsertTx(ctx, jobs.RefundArgs{RefundID: refundID})
}

func (p publisher) EnqueueAwardRevoke(ctx context.Context, awardID, batchID, staffID, reason string) error {
	return p.q.InsertTx(ctx, jobs.AwardRevokeArgs{AwardID: awardID, BatchID: batchID, StaffID: staffID, Reason: reason})
}

func (p publisher) EnqueueSubscriptionSync(ctx context.Context, subscriptionID string) error {
	return p.q.InsertTx(ctx, jobs.SubscriptionSyncArgs{SubscriptionID: subscriptionID})
}
