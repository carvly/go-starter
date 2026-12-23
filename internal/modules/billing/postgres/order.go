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
	platformpg "app.local/internal/platform/postgres"
)

type OrderRepository struct {
	handle *dbtx.Handle
}

func NewOrderRepository(handle *dbtx.Handle) *OrderRepository {
	return &OrderRepository{handle: handle}
}

const orderColumns = `id, user_id, product_id, product_code, listing_id, kind, origin, coalesce(subscription_id::text, ''), period_start, period_end,
	ownership, sandbox, amount_known, channel, channel_app, quantity, list_amount_cents, amount_cents,
	refunded_cents, currency, status, channel_txn_id, payment_scene, client_payload, client_payload_expires_at, idempotency_key, client_platform,
	client_version, expires_at, paid_at, closed_at, coalesce(promotion_id::text, ''), promotion_code, discount_cents, created_at, updated_at,
	fulfillment, delivery_confirmed_at, payer, check_attempts, next_check_at`

func scanOrder(row pgx.CollectableRow) (*domain.Order, error) {
	var v domain.Order
	var payload []byte
	if err := row.Scan(&v.ID, &v.UserID, &v.ProductID, &v.ProductCode, &v.ListingID, &v.Kind, &v.Origin, &v.SubscriptionID,
		&v.PeriodStart, &v.PeriodEnd, &v.Ownership, &v.Sandbox, &v.AmountKnown, &v.Channel, &v.ChannelApp, &v.Quantity,
		&v.ListAmountCents, &v.AmountCents, &v.RefundedCents, &v.Currency, &v.Status, &v.ChannelTxnID, &v.PaymentScene, &payload, &v.ClientPayloadExpiresAt, &v.IdempotencyKey,
		&v.ClientPlatform, &v.ClientVersion, &v.ExpiresAt, &v.PaidAt, &v.ClosedAt, &v.PromotionID, &v.PromotionCode, &v.DiscountCents,
		&v.CreatedAt, &v.UpdatedAt, &v.Fulfillment, &v.DeliveryConfirmedAt, &v.Payer, &v.CheckAttempts, &v.NextCheckAt); err != nil {
		return nil, err
	}
	if payload != nil {
		if err := json.Unmarshal(payload, &v.ClientPayload); err != nil {
			return nil, fmt.Errorf("decode client_payload of order %s: %w", v.ID, err)
		}
	}
	return &v, nil
}

func (r *OrderRepository) Create(ctx context.Context, v *domain.Order) error {
	var payload []byte
	if v.ClientPayload != nil {
		var err error
		if payload, err = json.Marshal(v.ClientPayload); err != nil {
			return fmt.Errorf("postgres: create order: %w", err)
		}
	}
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO orders (id, user_id, product_id, product_code, listing_id, channel, channel_app, quantity, list_amount_cents,
			amount_cents, currency, status, channel_txn_id, payment_scene, client_payload, client_payload_expires_at, idempotency_key,
			client_platform, client_version, expires_at, paid_at, closed_at, kind, refunded_cents, promotion_id, promotion_code, discount_cents,
			origin, subscription_id, period_start, period_end, ownership, sandbox, amount_known, fulfillment, delivery_confirmed_at, payer,
			created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24,
			NULLIF($25, '')::uuid, $26, $27, $28, NULLIF($29, '')::uuid, $30, $31, $32, $33, $34, $35, $36, $37, now(), now())
		RETURNING created_at, updated_at`,
		v.ID, v.UserID, v.ProductID, v.ProductCode, v.ListingID, v.Channel, v.ChannelApp, v.Quantity, v.ListAmountCents,
		v.AmountCents, v.Currency, v.Status, v.ChannelTxnID, v.PaymentScene, payload, v.ClientPayloadExpiresAt, v.IdempotencyKey,
		v.ClientPlatform, v.ClientVersion,
		v.ExpiresAt, v.PaidAt, v.ClosedAt, v.Kind, v.RefundedCents, v.PromotionID, v.PromotionCode, v.DiscountCents,
		v.Origin, v.SubscriptionID, v.PeriodStart, v.PeriodEnd, v.Ownership, v.Sandbox, v.AmountKnown,
		v.Fulfillment, v.DeliveryConfirmedAt, v.Payer,
	).Scan(&v.CreatedAt, &v.UpdatedAt)
	switch platformpg.UniqueViolation(err) {
	case "uk_orders_user_id_idempotency_key":
		return domain.ErrIdempotencyKeyTaken
	case "uk_orders_channel_txn_id":
		return domain.ErrChannelTxnTaken
	}
	if err != nil {
		return fmt.Errorf("postgres: create order: %w", err)
	}
	return nil
}

func (r *OrderRepository) one(ctx context.Context, query string, args ...any) (*domain.Order, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: get order: %w", err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanOrder)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrOrderNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: get order: %w", err)
	}
	return v, nil
}

func (r *OrderRepository) Get(ctx context.Context, id string) (*domain.Order, error) {
	return r.one(ctx, `SELECT `+orderColumns+` FROM orders WHERE id = $1`, id)
}

func (r *OrderRepository) Lock(ctx context.Context, id string) (*domain.Order, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	return r.one(ctx, `SELECT `+orderColumns+` FROM orders WHERE id = $1 FOR UPDATE`, id)
}

func (r *OrderRepository) OrderByChannelTxn(ctx context.Context, channel, txnID string) (*domain.Order, error) {
	return r.one(ctx, `SELECT `+orderColumns+` FROM orders WHERE channel = $1 AND channel_txn_id = $2`, channel, txnID)
}

func (r *OrderRepository) LockByChannelTxn(ctx context.Context, channel, txnID string) (*domain.Order, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	return r.one(ctx, `SELECT `+orderColumns+` FROM orders WHERE channel = $1 AND channel_txn_id = $2 FOR UPDATE`, channel, txnID)
}

func (r *OrderRepository) SaveStoreOrder(ctx context.Context, v *domain.Order) error {
	_, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE orders SET product_id = $2, product_code = $3, listing_id = $4, kind = $5, channel_app = $6,
			list_amount_cents = $7, amount_cents = $8, currency = $9, status = $10, channel_txn_id = $11,
			paid_at = $12, subscription_id = NULLIF($13, '')::uuid, period_start = $14, period_end = $15,
			origin = $16, ownership = $17, sandbox = $18, amount_known = $19,
			created_at = CASE WHEN $16 = 'channel' THEN $20 ELSE created_at END, updated_at = now()
		WHERE id = $1`, v.ID, v.ProductID, v.ProductCode, v.ListingID, v.Kind, v.ChannelApp, v.ListAmountCents,
		v.AmountCents, v.Currency, v.Status, v.ChannelTxnID, v.PaidAt, v.SubscriptionID, v.PeriodStart, v.PeriodEnd,
		v.Origin, v.Ownership, v.Sandbox, v.AmountKnown, v.CreatedAt)
	if platformpg.UniqueViolation(err) == "uk_orders_channel_txn_id" {
		return domain.ErrChannelTxnTaken
	}
	if err != nil {
		return fmt.Errorf("postgres: save store order: %w", err)
	}
	return nil
}

func (r *OrderRepository) OrdersBySubscription(ctx context.Context, subscriptionID string) ([]*domain.Order, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+orderColumns+` FROM orders
		WHERE subscription_id = $1 ORDER BY coalesce(period_start, paid_at, created_at), id`, subscriptionID)
	if err != nil {
		return nil, fmt.Errorf("postgres: list subscription orders: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanOrder)
	if err != nil {
		return nil, fmt.Errorf("postgres: list subscription orders: %w", err)
	}
	return items, nil
}

func (r *OrderRepository) GetByIdempotencyKey(ctx context.Context, userID, key string) (*domain.Order, error) {
	return r.one(ctx, `SELECT `+orderColumns+` FROM orders WHERE user_id = $1 AND idempotency_key = $2`, userID, key)
}

func (r *OrderRepository) SetInvocation(ctx context.Context, id string, inv domain.Invocation, usableAfter time.Time) (bool, error) {
	data, err := json.Marshal(inv.Payload)
	if err != nil {
		return false, fmt.Errorf("postgres: set invocation: %w", err)
	}
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE orders SET client_payload = $2, client_payload_expires_at = $3, payer = $4, sandbox = $5, updated_at = now()
		WHERE id = $1 AND status = $6 AND expires_at > $7 AND $3::timestamptz > $7`,
		id, data, inv.ExpiresAt, inv.Payer, inv.Sandbox, domain.OrderPending, usableAfter)
	if err != nil {
		return false, fmt.Errorf("postgres: set invocation: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// 不是 pending 时不写；订单不存在要报出来。
		_, err := r.Get(ctx, id)
		return false, err
	}
	return true, nil
}

func (r *OrderRepository) MarkPaid(ctx context.Context, id, channelTxnID string, paidAt time.Time, f domain.Fulfillment) error {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE orders SET status = $2, channel_txn_id = $3, paid_at = $4, fulfillment = $5, check_attempts = 0, next_check_at = NULL,
			updated_at = now()
		WHERE id = $1 AND status <> $2`, id, domain.OrderPaid, channelTxnID, paidAt, f)
	if platformpg.UniqueViolation(err) == "uk_orders_channel_txn_id" {
		return domain.ErrChannelTxnTaken
	}
	if err != nil {
		return fmt.Errorf("postgres: mark order paid: %w", err)
	}
	if tag.RowsAffected() == 0 {
		if _, err := r.Get(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (r *OrderRepository) MarkDeliveryConfirmed(ctx context.Context, id string, at time.Time) error {
	_, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE orders SET delivery_confirmed_at = $2, updated_at = now()
		WHERE id = $1 AND fulfillment = $3 AND delivery_confirmed_at IS NULL`, id, at, domain.FulfillmentDelivered)
	if err != nil {
		return fmt.Errorf("postgres: mark delivery confirmed: %w", err)
	}
	return nil
}

func (r *OrderRepository) UnconfirmedDeliveries(ctx context.Context, channels []string, paidBefore, now time.Time, limit int) ([]*domain.Order, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT `+orderColumns+` FROM orders
		WHERE channel = ANY($1) AND fulfillment = $2 AND delivery_confirmed_at IS NULL AND paid_at <= $3
			AND (next_check_at IS NULL OR next_check_at <= $4)
		ORDER BY paid_at, id LIMIT $5`, channels, domain.FulfillmentDelivered, paidBefore, now, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: unconfirmed deliveries: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanOrder)
	if err != nil {
		return nil, fmt.Errorf("postgres: unconfirmed deliveries: %w", err)
	}
	return items, nil
}

func (r *OrderRepository) ScheduleCheck(ctx context.Context, id string, next time.Time) (int, error) {
	var n int
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		UPDATE orders SET check_attempts = check_attempts + 1, next_check_at = $2, updated_at = now() WHERE id = $1
		RETURNING check_attempts`, id, next).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, domain.ErrOrderNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("postgres: defer order check: %w", err)
	}
	return n, nil
}

func (r *OrderRepository) MarkClosed(ctx context.Context, id string, closedAt time.Time) (bool, error) {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `
		UPDATE orders SET status = $2, closed_at = $3, updated_at = now() WHERE id = $1 AND status = $4`,
		id, domain.OrderClosed, closedAt, domain.OrderPending)
	if err != nil {
		return false, fmt.Errorf("postgres: mark order closed: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (r *OrderRepository) DueOrders(ctx context.Context, now time.Time, limit int) ([]*domain.Order, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+orderColumns+` FROM orders
		WHERE status = $1 AND expires_at <= $2 AND (next_check_at IS NULL OR next_check_at <= $2)
		ORDER BY expires_at, id LIMIT $3`, domain.OrderPending, now, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: due orders: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanOrder)
	if err != nil {
		return nil, fmt.Errorf("postgres: due orders: %w", err)
	}
	return items, nil
}

func (r *OrderRepository) AddRefunded(ctx context.Context, id string, cents int64) error {
	tag, err := r.handle.Resolve(ctx).Exec(ctx, `UPDATE orders SET refunded_cents = refunded_cents + $2, updated_at = now() WHERE id = $1`, id, cents)
	if err != nil {
		return fmt.Errorf("postgres: add refunded: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrOrderNotFound
	}
	return nil
}

func (r *OrderRepository) HasPaid(ctx context.Context, userID string) (bool, error) {
	var paid bool
	err := r.handle.Resolve(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM orders WHERE user_id = $1 AND status = 'paid')`, userID).Scan(&paid)
	if err != nil {
		return false, fmt.Errorf("postgres: has paid order: %w", err)
	}
	return paid, nil
}

func (r *OrderRepository) PageByUser(ctx context.Context, userID, cursor string, limit int) ([]*domain.Order, string, error) {
	limit = platformpg.CursorLimit(limit, domain.DefaultListLimit, domain.MaxListLimit)
	createdAt, id, hasCursor, err := platformpg.DecodeCursor(cursor)
	if err != nil {
		return nil, "", domain.ErrInvalidCursor
	}
	q := r.handle.Resolve(ctx)
	var rows pgx.Rows
	if hasCursor {
		rows, err = q.Query(ctx, `SELECT `+orderColumns+` FROM orders WHERE user_id = $1 AND (created_at, id) < ($2, $3)
			ORDER BY created_at DESC, id DESC LIMIT $4`, userID, createdAt, id, limit+1)
	} else {
		rows, err = q.Query(ctx, `SELECT `+orderColumns+` FROM orders WHERE user_id = $1
			ORDER BY created_at DESC, id DESC LIMIT $2`, userID, limit+1)
	}
	if err != nil {
		return nil, "", fmt.Errorf("postgres: page orders: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanOrder)
	if err != nil {
		return nil, "", fmt.Errorf("postgres: page orders: %w", err)
	}
	page, next := platformpg.CursorPage(items, limit, func(v *domain.Order) (time.Time, string) { return v.CreatedAt, v.ID })
	return page, next, nil
}
