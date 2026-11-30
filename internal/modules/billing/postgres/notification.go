package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/dbtx"
)

// ChannelNotificationRepository 实现 domain.ChannelNotificationRepository。
type ChannelNotificationRepository struct {
	handle *dbtx.Handle
}

func NewChannelNotificationRepository(handle *dbtx.Handle) *ChannelNotificationRepository {
	return &ChannelNotificationRepository{handle: handle}
}

// payment 是 channel_notifications.payment 的 JSON 形式。
type payment struct {
	ChannelTxnID string    `json:"channel_txn_id"`
	AmountCents  int64     `json:"amount_cents"`
	Currency     string    `json:"currency"`
	PaidAt       time.Time `json:"paid_at"`
}

// refund 是 channel_notifications.refund 的 JSON 形式。
type refund struct {
	State           domain.ChannelRefundState `json:"state"`
	ChannelRefundID string                    `json:"channel_refund_id"`
	AmountCents     int64                     `json:"amount_cents"`
	SucceededAt     *time.Time                `json:"succeeded_at,omitempty"`
	Reason          string                    `json:"reason"`
}

func (r *ChannelNotificationRepository) InsertNotification(ctx context.Context, v *domain.ChannelNotification) (bool, error) {
	var data, refundData []byte
	if p := v.Notification.Payment; p != nil {
		var err error
		if data, err = json.Marshal(payment{ChannelTxnID: p.ChannelTxnID, AmountCents: p.AmountCents, Currency: p.Currency, PaidAt: p.PaidAt}); err != nil {
			return false, fmt.Errorf("postgres: insert channel notification: %w", err)
		}
	}
	if x := v.Notification.Refund; x != nil {
		var err error
		if refundData, err = json.Marshal(refund{State: x.State, ChannelRefundID: x.ChannelRefundID, AmountCents: x.AmountCents, SucceededAt: x.SucceededAt, Reason: x.Reason}); err != nil {
			return false, fmt.Errorf("postgres: insert channel notification: %w", err)
		}
	}
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		INSERT INTO channel_notifications (id, channel, notification_id, order_number, payment, refund_number, refund, status, error, received_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (channel, notification_id) DO NOTHING`,
		v.ID, v.Channel, v.Notification.NotificationID, v.Notification.OrderNumber, data, v.Notification.RefundNumber, refundData,
		v.Status, v.Error, v.ReceivedAt)
	if err != nil {
		return false, fmt.Errorf("postgres: insert channel notification: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (r *ChannelNotificationRepository) LockNotification(ctx context.Context, id string) (*domain.ChannelNotification, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	var v domain.ChannelNotification
	var data, refundData []byte
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		SELECT id, channel, notification_id, order_number, payment, refund_number, refund, status, error, received_at, processed_at
		FROM channel_notifications WHERE id = $1 FOR UPDATE`, id).
		Scan(&v.ID, &v.Channel, &v.Notification.NotificationID, &v.Notification.OrderNumber, &data, &v.Notification.RefundNumber, &refundData,
			&v.Status, &v.Error, &v.ReceivedAt, &v.ProcessedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrChannelNotificationNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: lock channel notification: %w", err)
	}
	if data != nil {
		var p payment
		if err := json.Unmarshal(data, &p); err != nil {
			return nil, fmt.Errorf("postgres: decode payment of channel notification %s: %w", id, err)
		}
		v.Notification.Payment = &domain.PaymentResult{ChannelTxnID: p.ChannelTxnID, AmountCents: p.AmountCents, Currency: p.Currency, PaidAt: p.PaidAt}
	}
	if refundData != nil {
		var x refund
		if err := json.Unmarshal(refundData, &x); err != nil {
			return nil, fmt.Errorf("postgres: decode refund of channel notification %s: %w", id, err)
		}
		v.Notification.Refund = &domain.ChannelRefund{State: x.State, ChannelRefundID: x.ChannelRefundID, AmountCents: x.AmountCents, SucceededAt: x.SucceededAt, Reason: x.Reason}
	}
	return &v, nil
}

func (r *ChannelNotificationRepository) FinishNotification(ctx context.Context, id string, status domain.NotificationStatus, reason string, at time.Time) error {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE channel_notifications SET status = $2, error = $3, processed_at = $4 WHERE id = $1`, id, status, reason, at)
	if err != nil {
		return fmt.Errorf("postgres: finish channel notification: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrChannelNotificationNotFound
	}
	return nil
}

func (r *ChannelNotificationRepository) PurgeNotifications(ctx context.Context, before time.Time, limit int) (int, error) {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		DELETE FROM channel_notifications WHERE id IN (
			SELECT id FROM channel_notifications WHERE status = $1 AND processed_at < $2 LIMIT $3)`,
		domain.NotificationDone, before, limit)
	if err != nil {
		return 0, fmt.Errorf("postgres: purge channel notifications: %w", err)
	}
	return int(tag.RowsAffected()), nil
}
