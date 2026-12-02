SET lock_timeout = '5s';

CREATE TABLE subscriptions (
    id UUID,
    user_id UUID NOT NULL,
    product_id UUID NOT NULL,
    tier_group TEXT NOT NULL,
    channel TEXT NOT NULL,
    channel_app TEXT NOT NULL,
    channel_ref TEXT NOT NULL,
    channel_group TEXT NOT NULL,
    history_revision TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    auto_renew BOOLEAN NOT NULL,
    ownership TEXT NOT NULL,
    sandbox BOOLEAN NOT NULL,
    current_transaction_id TEXT NOT NULL,
    current_period_start TIMESTAMPTZ NOT NULL,
    current_period_end TIMESTAMPTZ NOT NULL,
    grace_until TIMESTAMPTZ,
    pending_product_id UUID,
    observed_at TIMESTAMPTZ NOT NULL,
    channel_revoked_at TIMESTAMPTZ,
    next_sync_at TIMESTAMPTZ,
    synced_at TIMESTAMPTZ,
    sync_error TEXT NOT NULL DEFAULT '',
    ended_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_subscriptions PRIMARY KEY (id),
    CONSTRAINT uk_subscriptions_channel_channel_app_channel_ref UNIQUE (channel, channel_app, channel_ref)
);

-- 前台订阅列表：WHERE user_id = $1 ORDER BY created_at DESC, id DESC。
CREATE INDEX idx_subscriptions_user_id_created_at_id ON subscriptions (user_id, created_at DESC, id DESC);
-- 补漏扫描：未注销且 next_sync_at 到期的订阅。
CREATE INDEX idx_subscriptions_next_sync_at_id ON subscriptions (next_sync_at, id) WHERE deleted_at IS NULL AND next_sync_at IS NOT NULL;
-- 通知和交易反查当前订阅。
CREATE INDEX idx_subscriptions_current_transaction_id ON subscriptions (current_transaction_id);
-- 后台状态与到期筛选。
CREATE INDEX idx_subscriptions_status_current_period_end ON subscriptions (status, current_period_end, id);
CREATE INDEX idx_subscriptions_current_period_end_id ON subscriptions (current_period_end, id);

COMMENT ON TABLE subscriptions IS '商店自动续费订阅：一个渠道原交易号一条订阅链；注销后保留财务映射和 tombstone';
COMMENT ON COLUMN subscriptions.id IS '订阅 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN subscriptions.user_id IS '归属用户（users.id），无外键；认领后不可转移';
COMMENT ON COLUMN subscriptions.product_id IS '当前商品（products.id），无外键';
COMMENT ON COLUMN subscriptions.tier_group IS '内部档位组';
COMMENT ON COLUMN subscriptions.channel IS '商店渠道，如 apple';
COMMENT ON COLUMN subscriptions.channel_app IS '渠道应用，如 Apple bundleId';
COMMENT ON COLUMN subscriptions.channel_ref IS '渠道订阅链标识，Apple originalTransactionId';
COMMENT ON COLUMN subscriptions.channel_group IS '渠道订阅组，Apple subscriptionGroupIdentifier，不等于内部档位组';
COMMENT ON COLUMN subscriptions.history_revision IS 'Get Transaction History 游标；敏感同步状态，不写日志或响应';
COMMENT ON COLUMN subscriptions.status IS '状态：active、grace、on_hold、expired、revoked';
COMMENT ON COLUMN subscriptions.auto_renew IS '是否自动续费；false 时仍保留已付周期权益';
COMMENT ON COLUMN subscriptions.ownership IS '归属方式：purchased（本人购买）、family_shared（家庭共享）';
COMMENT ON COLUMN subscriptions.sandbox IS '是否 Sandbox 交易；Sandbox 不计收入';
COMMENT ON COLUMN subscriptions.current_transaction_id IS '当前访问周期对应的渠道交易号';
COMMENT ON COLUMN subscriptions.current_period_start IS '当前已付周期开始时间';
COMMENT ON COLUMN subscriptions.current_period_end IS '当前已付周期结束时间，不含宽限期';
COMMENT ON COLUMN subscriptions.grace_until IS '宽限期权益截止；NULL 表示不在宽限期';
COMMENT ON COLUMN subscriptions.pending_product_id IS '延期到下期生效的商品；NULL 表示没有延期变更';
COMMENT ON COLUMN subscriptions.observed_at IS '签名交易与续期信息中较新的 signedDate，用于拒绝旧快照';
COMMENT ON COLUMN subscriptions.channel_revoked_at IS '当前交易的渠道撤销时间；NULL 表示未撤销或已反转';
COMMENT ON COLUMN subscriptions.next_sync_at IS '下次补漏同步时间；NULL 表示不再自动同步';
COMMENT ON COLUMN subscriptions.synced_at IS '最近一次成功同步时间；NULL 表示尚未成功';
COMMENT ON COLUMN subscriptions.sync_error IS '最近一次同步错误，给人看';
COMMENT ON COLUMN subscriptions.ended_at IS '权益最终结束时间；NULL 表示尚未结束';
COMMENT ON COLUMN subscriptions.deleted_at IS '用户注销 tombstone；NULL 表示用户未注销，置位后绝不重建权益';
COMMENT ON COLUMN subscriptions.created_at IS '创建时间';
COMMENT ON COLUMN subscriptions.updated_at IS '最后修改时间';

CREATE TABLE subscription_revocations (
    id UUID,
    order_id UUID NOT NULL,
    user_id UUID NOT NULL,
    channel TEXT NOT NULL,
    transaction_id TEXT NOT NULL,
    observed_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_subscription_revocations PRIMARY KEY (id),
    CONSTRAINT uk_subscription_revocations_channel_transaction UNIQUE (channel, transaction_id)
);
CREATE INDEX idx_subscription_revocations_order_id ON subscription_revocations (order_id, observed_at, id);
COMMENT ON TABLE subscription_revocations IS '家庭共享等不发生资金退款的渠道撤销事实；与 refunds 严格分开';
COMMENT ON COLUMN subscription_revocations.order_id IS '被撤销交易对应的订单（orders.id），无外键';
COMMENT ON COLUMN subscription_revocations.user_id IS '被撤销用户（users.id），无外键';
COMMENT ON COLUMN subscription_revocations.channel IS '商店渠道，如 apple';
COMMENT ON COLUMN subscription_revocations.transaction_id IS '被撤销的渠道交易号';
COMMENT ON COLUMN subscription_revocations.observed_at IS '渠道事件 signedDate，用于乱序幂等';
COMMENT ON COLUMN subscription_revocations.revoked_at IS '渠道撤销生效时间';

ALTER TABLE orders ADD COLUMN subscription_id UUID;
ALTER TABLE orders ADD COLUMN period_start TIMESTAMPTZ;
ALTER TABLE orders ADD COLUMN period_end TIMESTAMPTZ;
ALTER TABLE orders ADD COLUMN origin TEXT NOT NULL DEFAULT 'client';
ALTER TABLE orders ADD COLUMN ownership TEXT NOT NULL DEFAULT 'purchased';
ALTER TABLE orders ADD COLUMN sandbox BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE orders ADD COLUMN amount_known BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE orders ADD CONSTRAINT ck_orders_amount_known CHECK ((amount_known AND amount_cents >= 0) OR (NOT amount_known AND amount_cents = 0 AND currency = ''));
-- 订阅详情的关联订单。
CREATE INDEX idx_orders_subscription_id_created_at ON orders (subscription_id, created_at, id) WHERE subscription_id IS NOT NULL;
COMMENT ON COLUMN orders.subscription_id IS '所属商店订阅（subscriptions.id），无外键；非订阅订单为 NULL';
COMMENT ON COLUMN orders.period_start IS '商店订阅交易的计费周期开始；非商店订阅订单为 NULL';
COMMENT ON COLUMN orders.period_end IS '商店订阅交易的计费周期结束；非商店订阅订单为 NULL';
COMMENT ON COLUMN orders.origin IS '来源：client（客户端下单或提交购买）、channel（商店交易历史补建）';
COMMENT ON COLUMN orders.ownership IS '归属方式：purchased、family_shared';
COMMENT ON COLUMN orders.sandbox IS '是否 Sandbox 交易；Sandbox 不计收入';
COMMENT ON COLUMN orders.amount_known IS '金额是否已知；false 时 amount_cents=0、currency 为空，表示渠道未提供而非免费';
COMMENT ON COLUMN orders.kind IS '类型：purchase（首购或档位变化）、upgrade（月卡升级补差价）、renewal（同商品订阅续费）';
COMMENT ON COLUMN orders.amount_cents IS '订单金额，最小货币单位；amount_known=false 时固定为 0，表示未知而非免费';
COMMENT ON COLUMN orders.currency IS 'ISO 4217 币种代码；amount_known=false 时为空串';

ALTER TABLE channel_notifications ADD COLUMN notification_type TEXT NOT NULL DEFAULT '';
ALTER TABLE channel_notifications ADD COLUMN transaction_id TEXT NOT NULL DEFAULT '';
ALTER TABLE channel_notifications ADD COLUMN original_transaction_id TEXT NOT NULL DEFAULT '';
ALTER TABLE channel_notifications ADD COLUMN store_event JSONB;
-- 客户端认领时按订阅链读取全部待认领事件。
CREATE INDEX idx_channel_notifications_unclaimed_original_txn ON channel_notifications (channel, original_transaction_id, received_at, id) WHERE status IN ('pending', 'unclaimed');
COMMENT ON COLUMN channel_notifications.notification_type IS '渠道通知类型，如 DID_RENEW、REFUND；普通支付通知为空串';
COMMENT ON COLUMN channel_notifications.transaction_id IS '签名交易号；普通支付通知为空串';
COMMENT ON COLUMN channel_notifications.original_transaction_id IS '签名原交易号；普通支付通知为空串';
COMMENT ON COLUMN channel_notifications.store_event IS '验签后的完整归一化商店交易和续期事实，不含原始 JWS；普通支付通知为 NULL';
COMMENT ON COLUMN channel_notifications.status IS '状态：pending（待处理）、done（已处理）、failed（处理失败）、unclaimed（等待用户认领）';

ALTER TABLE refunds ADD COLUMN amount_known BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE refunds ADD COLUMN revokes_access BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE refunds ADD COLUMN observed_at TIMESTAMPTZ;
ALTER TABLE refunds ADD COLUMN reversed_at TIMESTAMPTZ;
ALTER TABLE refunds DROP CONSTRAINT ck_refunds_amount_cents;
ALTER TABLE refunds ADD CONSTRAINT ck_refunds_amount_cents CHECK ((amount_known AND amount_cents > 0) OR (NOT amount_known AND amount_cents = 0));
CREATE UNIQUE INDEX uk_refunds_channel_refund_id ON refunds (channel, channel_refund_id) WHERE channel_refund_id <> '';
COMMENT ON COLUMN refunds.amount_known IS '退款金额是否已知；false 时 amount_cents=0，不累加订单已退金额';
COMMENT ON COLUMN refunds.revokes_access IS '渠道是否要求撤销访问';
COMMENT ON COLUMN refunds.observed_at IS '渠道事件的 signedDate，用于乱序幂等；NULL 表示商户发起退款没有该值';
COMMENT ON COLUMN refunds.reversed_at IS '退款反转时间；NULL 表示未反转';
COMMENT ON COLUMN refunds.status IS '状态：pending、succeeded、failed、abnormal、reversed（退款已反转，释放预留）';
COMMENT ON COLUMN refunds.initiator IS '发起方：staff、system、channel（App Store 等渠道已发生的退款或撤销）';
COMMENT ON COLUMN refunds.amount_cents IS '退款金额，最小货币单位；amount_known=false 时固定为 0，表示未知';

-- 订阅换档会结束旧计划并在新周期锚点创建新计划；同一锚点仍只能有一条计划。
ALTER TABLE quota_allowances DROP CONSTRAINT uk_quota_allowances_source_type_source_id_key_card_id;
ALTER TABLE quota_allowances ADD CONSTRAINT uk_quota_allowances_source_key_card_anchor
    UNIQUE NULLS NOT DISTINCT (source_type, source_id, key, card_id, anchor_at);

ALTER TABLE quota_buckets ADD COLUMN refund_id UUID;
-- 退款反转精确找到因该退款收回且仍可恢复的桶。
CREATE INDEX idx_quota_buckets_refund_id ON quota_buckets (refund_id) WHERE refund_id IS NOT NULL AND revoked_at IS NOT NULL;
COMMENT ON COLUMN quota_buckets.refund_id IS '导致桶收回的退款（refunds.id），无外键；非渠道退款收回为 NULL';

-- 订阅详情按用户聚合订单外和订单内的待处理。
CREATE INDEX idx_payment_issues_user_id ON payment_issues (user_id, created_at, id) WHERE user_id IS NOT NULL;

RESET lock_timeout;
