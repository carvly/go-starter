//go:build integration

package postgres_test

import (
	"testing"
	"time"

	"uuid"

	"app.local/internal/modules/billing"
	"app.local/internal/platform/migrate"
	"app.local/internal/platform/postgres/pgtest"
)

func TestMigration_SubscriptionDownCleansEntitlements(t *testing.T) {
	pool := pgtest.Pool(t, billing.Migrations)
	ctx := t.Context()
	user, subscription, product := uuid.NewV7().String(), uuid.NewV7().String(), uuid.NewV7().String()
	now := time.Now()
	if _, err := pool.Exec(ctx, `INSERT INTO subscriptions (id, user_id, product_id, tier_group, channel, channel_app, channel_ref, channel_group,
		status, auto_renew, ownership, sandbox, current_transaction_id, current_period_start, current_period_end, observed_at)
		VALUES ($1, $2, $3, 'plan', 'apple', 'com.example.app', 'original-down', 'group', 'active', true, 'purchased', false, 'txn-down', $4, $5, $4)`,
		subscription, user, product, now, now.AddDate(0, 1, 0)); err != nil {
		t.Fatal(err)
	}
	for _, anchor := range []time.Time{now, now.AddDate(0, 1, 0)} {
		allowance := uuid.NewV7().String()
		if _, err := pool.Exec(ctx, `INSERT INTO quota_allowances (id, user_id, key, amount, per, source_type, source_id, anchor_at, next_at, ends_at)
			VALUES ($1, $2, 'credits', 5000, 'P1M', 'subscription', $3, $4, $4, $5)`, allowance, user, subscription, anchor, anchor.AddDate(0, 1, 0)); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO quota_buckets (id, user_id, key, kind, source_type, source_id, period_start, granted, remaining, starts_at, expires_at)
			VALUES ($1, $2, 'credits', 'period', 'allowance', $3, $4, 5000, 5000, $4, $5)`, uuid.NewV7().String(), user, allowance, anchor, anchor.AddDate(0, 1, 0)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO entitlement_segments (id, user_id, type, name, level, source_type, source_id, product_id, starts_at)
		VALUES ($1, $2, 'tier', 'plan', 2, 'subscription', $3, $4, $5)`, uuid.NewV7().String(), user, subscription, product, now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO entitlement_states (user_id, type, name, level) VALUES ($1, 'tier', 'plan', 2)`, user); err != nil {
		t.Fatal(err)
	}
	order := uuid.NewV7().String()
	if _, err := pool.Exec(ctx, `INSERT INTO orders (id, user_id, product_id, product_code, listing_id, channel, quantity,
		list_amount_cents, amount_cents, currency, status, channel_txn_id, idempotency_key, expires_at, paid_at, amount_known)
		VALUES ($1, $2, $3, 'pro', $4, 'apple', 1, 0, 0, '', 'paid', 'txn-unknown-amount', 'down-order', $5, $5, false)`,
		order, user, product, uuid.NewV7().String(), now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO refunds (id, order_id, user_id, channel, amount_cents, currency, status, initiator,
		idempotency_key, channel_refund_id, amount_known) VALUES ($1, $2, $3, 'apple', 0, '', 'succeeded', 'channel', 'channel:txn-unknown-amount', 'txn-unknown-amount', false)`,
		uuid.NewV7().String(), order, user); err != nil {
		t.Fatal(err)
	}
	runner, err := migrate.NewRunner(pool.Config().ConnString(), []migrate.Source{billing.Migrations})
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Down("billing"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"quota_allowances", "quota_buckets", "entitlement_segments"} {
		var count int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("down 后 %s 仍有 %d 行", table, count)
		}
	}
	var refunds, orders int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM refunds), (SELECT count(*) FROM orders)`).Scan(&refunds, &orders); err != nil {
		t.Fatal(err)
	}
	if refunds != 0 || orders != 1 {
		t.Fatalf("down 应只删除旧结构无法表达的退款并保留订单：refunds=%d orders=%d", refunds, orders)
	}
	var level int
	var validUntil *time.Time
	if err := pool.QueryRow(ctx, `SELECT level, valid_until FROM entitlement_states WHERE user_id = $1`, user).Scan(&level, &validUntil); err != nil {
		t.Fatal(err)
	}
	if level != 0 || validUntil == nil {
		t.Fatalf("旧代码应立即重算剩余权益：level=%d valid_until=%v", level, validUntil)
	}
	if err := runner.Up(); err != nil {
		t.Fatal(err)
	}
}
