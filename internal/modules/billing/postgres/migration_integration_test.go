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

func TestMigration_SubscriptionDownCleansMembership(t *testing.T) {
	pool := pgtest.Pool(t, billing.Migrations)
	ctx := t.Context()
	user, subscription, product := uuid.NewV7().String(), uuid.NewV7().String(), uuid.NewV7().String()
	now := time.Now()
	if _, err := pool.Exec(ctx, `INSERT INTO subscriptions (id, user_id, product_id, channel, channel_app, channel_ref, channel_group,
		status, auto_renew, ownership, sandbox, current_transaction_id, current_period_start, current_period_end, observed_at)
		VALUES ($1, $2, $3, 'apple', 'com.example.app', 'original-down', 'group', 'active', true, 'purchased', false, 'txn-down', $4, $5, $4)`,
		subscription, user, product, now, now.AddDate(0, 1, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO membership_segments (id, user_id, level, source_type, source_id, product_id, starts_at, ends_at)
		VALUES ($1, $2, 2, 'subscription', $3, $4, $5, $6)`, uuid.NewV7().String(), user, subscription, product, now, now.AddDate(0, 1, 0)); err != nil {
		t.Fatal(err)
	}
	card, term := uuid.NewV7().String(), uuid.NewV7().String()
	if _, err := pool.Exec(ctx, `INSERT INTO membership_terms (id, user_id, level, source_type, source_id, granted_at, duration, count)
		VALUES ($1, $2, 1, 'award', $3, $4, 'P1M', 1)`, term, user, card, now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO membership_segments (id, user_id, level, source_type, source_id, term_id, starts_at, ends_at)
		VALUES ($1, $2, 1, 'award', $3, $4, $5, $6)`, uuid.NewV7().String(), user, card, term, now.AddDate(0, 1, 0), now.AddDate(0, 2, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO membership_states (user_id, level, valid_until, version) VALUES ($1, 2, $2, 1)`, user, now.AddDate(0, 1, 0)); err != nil {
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
	var subscriptionSegments, cardSegments int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE source_type = 'subscription'), count(*) FILTER (WHERE source_type <> 'subscription')
		FROM membership_segments`).Scan(&subscriptionSegments, &cardSegments); err != nil {
		t.Fatal(err)
	}
	if subscriptionSegments != 0 || cardSegments != 1 {
		t.Fatalf("down 只删订阅的时段，保留会员卡时长的：subscription=%d card=%d", subscriptionSegments, cardSegments)
	}
	var refunds, orders int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM refunds), (SELECT count(*) FROM orders)`).Scan(&refunds, &orders); err != nil {
		t.Fatal(err)
	}
	if refunds != 0 || orders != 1 {
		t.Fatalf("down 应只删除旧结构无法表达的退款并保留订单：refunds=%d orders=%d", refunds, orders)
	}
	var validUntil *time.Time
	if err := pool.QueryRow(ctx, `SELECT valid_until FROM membership_states WHERE user_id = $1`, user).Scan(&validUntil); err != nil {
		t.Fatal(err)
	}
	if validUntil == nil || validUntil.After(time.Now()) {
		t.Fatalf("快照立即到期，由重排按剩下的会员时长重算：valid_until=%v", validUntil)
	}
	if err := runner.Up(); err != nil {
		t.Fatal(err)
	}
}
