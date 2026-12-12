SET lock_timeout = '5s';

-- 回滚后旧代码不认识订阅来源：先删除订阅的时段，让这些用户的快照立即到期，由重排按剩下的会员时长重算；保留订单、退款等
-- 财务事实。
UPDATE membership_states SET valid_until = now(), updated_at = now()
WHERE user_id IN (
    SELECT user_id FROM subscriptions
    UNION SELECT user_id FROM membership_segments WHERE source_type = 'subscription');
DELETE FROM membership_segments WHERE source_type = 'subscription';
UPDATE orders SET status = 'closed', closed_at = now(), updated_at = now() WHERE channel = 'apple' AND status = 'pending';

DROP INDEX uk_refunds_channel_refund_id;
-- 旧结构不能表达“金额未知”，不能用 0 或虚构金额冒充真实退款。
DELETE FROM refunds WHERE amount_known = FALSE;
ALTER TABLE refunds DROP CONSTRAINT ck_refunds_amount_cents;
ALTER TABLE refunds ADD CONSTRAINT ck_refunds_amount_cents CHECK (amount_cents > 0);
ALTER TABLE refunds DROP COLUMN amount_known;
ALTER TABLE refunds DROP COLUMN revokes_access;
ALTER TABLE refunds DROP COLUMN observed_at;
ALTER TABLE refunds DROP COLUMN reversed_at;

DROP INDEX idx_channel_notifications_unclaimed_original_txn;
ALTER TABLE channel_notifications DROP COLUMN notification_type;
ALTER TABLE channel_notifications DROP COLUMN transaction_id;
ALTER TABLE channel_notifications DROP COLUMN original_transaction_id;
ALTER TABLE channel_notifications DROP COLUMN store_event;

DROP INDEX idx_orders_subscription_id_created_at;
ALTER TABLE orders DROP CONSTRAINT ck_orders_amount_known;
ALTER TABLE orders DROP COLUMN subscription_id;
ALTER TABLE orders DROP COLUMN period_start;
ALTER TABLE orders DROP COLUMN period_end;
ALTER TABLE orders DROP COLUMN origin;
ALTER TABLE orders DROP COLUMN ownership;
ALTER TABLE orders DROP COLUMN sandbox;
ALTER TABLE orders DROP COLUMN amount_known;

DROP INDEX idx_payment_issues_user_id;
DROP TABLE subscription_revocations;
DROP TABLE subscriptions;

RESET lock_timeout;
