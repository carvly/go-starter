-- billing 的全部表：商品目录、订单、档位与功能时段、权益快照、额度账本、计量项与费率。
-- 枚举列按 docs/agents/database.md 用 text + 代码常量，取值写进列注释。

CREATE TABLE products (
    id UUID,
    code TEXT NOT NULL,
    kind TEXT NOT NULL,
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    period TEXT NOT NULL DEFAULT '',
    grants JSONB NOT NULL,
    purchase_requires JSONB,
    status TEXT NOT NULL,
    version BIGINT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_products PRIMARY KEY (id),
    CONSTRAINT uk_products_code UNIQUE (code)
);

-- 商品只有几十个，后台列表全表排序即可，不建排序索引。

COMMENT ON TABLE products IS '商品：渠道无关，价格在上架项上；权益只由 grants 决定';
COMMENT ON COLUMN products.id IS '商品 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN products.code IS '稳定的业务编码，如 plan_pro_monthly，发布后不能改';
COMMENT ON COLUMN products.kind IS '商品类型：subscription（自动续费）、non_renewing（月卡等一次性时长）、consumable（加油包、充值）、non_consumable（买断）';
COMMENT ON COLUMN products.title IS '名称，展示用';
COMMENT ON COLUMN products.description IS '说明，展示用';
COMMENT ON COLUMN products.period IS '订阅、月卡的计费周期（ISO 8601，如 P1M、P1Y）；其它类型为空串';
COMMENT ON COLUMN products.grants IS '购买后给什么：[{type: tier|feature|quota, ...}]，格式见 billing 模块文档；发布后不能改';
COMMENT ON COLUMN products.purchase_requires IS '购买资格 {group, min_tier_level}；NULL 表示不限';
COMMENT ON COLUMN products.status IS '状态：draft（草稿）、active（已发布）、archived（已归档，不能再买）';
COMMENT ON COLUMN products.version IS '后台编辑的乐观锁版本，每次修改加 1';
COMMENT ON COLUMN products.created_at IS '创建时间';
COMMENT ON COLUMN products.updated_at IS '最后修改时间';

CREATE TABLE product_listings (
    id UUID,
    product_id UUID NOT NULL,
    channel TEXT NOT NULL,
    channel_app TEXT NOT NULL DEFAULT '',
    external_ref JSONB NOT NULL DEFAULT '{}'::jsonb,
    external_key TEXT NOT NULL DEFAULT '',
    price_source TEXT NOT NULL,
    audience JSONB NOT NULL DEFAULT '{}'::jsonb,
    starts_at TIMESTAMPTZ,
    ends_at TIMESTAMPTZ,
    sort BIGINT NOT NULL DEFAULT 0,
    status TEXT NOT NULL,
    version BIGINT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_product_listings PRIMARY KEY (id)
);

-- 同一渠道商品只对应一个上架项；我方定价的渠道没有渠道商品标识（external_key 为空），不受约束。
CREATE UNIQUE INDEX uk_product_listings_channel_channel_app_external_key ON product_listings (channel, channel_app, external_key) WHERE external_key <> '';
-- 后台按商品列上架项：WHERE product_id = $1。商品列表读全部 active 的上架项，表很小，不另建索引。
CREATE INDEX idx_product_listings_product_id ON product_listings (product_id);

COMMENT ON TABLE product_listings IS '上架项：商品在某个渠道、对某些端可见，价格在 listing_prices';
COMMENT ON COLUMN product_listings.id IS '上架项 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN product_listings.product_id IS '商品（products.id），无外键';
COMMENT ON COLUMN product_listings.channel IS '渠道：wechatpay、alipay 等，由渠道适配层定义';
COMMENT ON COLUMN product_listings.channel_app IS '渠道里的应用（如微信 appid）；渠道只有一个应用时为空串';
COMMENT ON COLUMN product_listings.external_ref IS '渠道里的商品标识，如 Apple {productId}；我方定价的渠道为 {}';
COMMENT ON COLUMN product_listings.external_key IS 'external_ref 的规范化写法（按键排序的 k=v，以 & 连接），用于唯一约束';
COMMENT ON COLUMN product_listings.price_source IS '价格由谁决定：merchant（我方定价）、channel（渠道定价，价格只是参考价）';
COMMENT ON COLUMN product_listings.audience IS '可见范围 {platforms, os, min_version, max_version, regions}，空表示不限';
COMMENT ON COLUMN product_listings.starts_at IS '上架时间；NULL 表示不限';
COMMENT ON COLUMN product_listings.ends_at IS '下架时间（不含）；NULL 表示不限';
COMMENT ON COLUMN product_listings.sort IS '排序，小的在前';
COMMENT ON COLUMN product_listings.status IS '状态：draft、active、archived';
COMMENT ON COLUMN product_listings.version IS '后台编辑的乐观锁版本，每次修改加 1';
COMMENT ON COLUMN product_listings.created_at IS '创建时间';
COMMENT ON COLUMN product_listings.updated_at IS '最后修改时间';

CREATE TABLE listing_prices (
    listing_id UUID NOT NULL,
    currency TEXT NOT NULL,
    amount_cents BIGINT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_listing_prices PRIMARY KEY (listing_id, currency),
    CONSTRAINT ck_listing_prices_amount_cents CHECK (amount_cents > 0)
);

COMMENT ON TABLE listing_prices IS '上架项在各币种上的价格：我方定价时就是下单价，渠道定价时是参考价；修改上架项时整体替换';
COMMENT ON COLUMN listing_prices.listing_id IS '上架项（product_listings.id），无外键';
COMMENT ON COLUMN listing_prices.currency IS 'ISO 4217 币种代码，如 CNY、USD';
COMMENT ON COLUMN listing_prices.amount_cents IS '价格，最小货币单位（分）';
COMMENT ON COLUMN listing_prices.created_at IS '写入时间';

CREATE TABLE meters (
    code TEXT,
    name TEXT NOT NULL,
    unit TEXT NOT NULL,
    quota_key TEXT NOT NULL,
    tier_group TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_meters PRIMARY KEY (code)
);

COMMENT ON TABLE meters IS '计量项：业务模块按它上报用量，billing 按费率计价后扣减额度';
COMMENT ON COLUMN meters.code IS '计量项编码，如 chat_tokens，发布后不能改';
COMMENT ON COLUMN meters.name IS '名称，展示用';
COMMENT ON COLUMN meters.unit IS '单位，展示用，如"千 token"';
COMMENT ON COLUMN meters.quota_key IS '扣哪种额度，如 credits';
COMMENT ON COLUMN meters.tier_group IS '按哪个档位组选专属费率；空串表示只有通用费率';
COMMENT ON COLUMN meters.created_at IS '创建时间';
COMMENT ON COLUMN meters.updated_at IS '最后修改时间';

CREATE TABLE meter_rates (
    id UUID,
    meter_code TEXT NOT NULL,
    tier_level BIGINT,
    credits BIGINT NOT NULL,
    per_units BIGINT NOT NULL,
    effective_from TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_meter_rates PRIMARY KEY (id),
    CONSTRAINT ck_meter_rates_credits CHECK (credits >= 0),
    CONSTRAINT ck_meter_rates_per_units CHECK (per_units > 0)
);

-- 计价时读一个计量项的全部费率版本：WHERE meter_code = $1 ORDER BY effective_from DESC。
CREATE INDEX idx_meter_rates_meter_code_effective_from ON meter_rates (meter_code, effective_from DESC);

COMMENT ON TABLE meter_rates IS '费率版本，只追加不修改：每 per_units 个单位扣 credits 点，按用量发生时刻选 effective_from 不晚于它的最新一条';
COMMENT ON COLUMN meter_rates.id IS '费率 ID，应用层生成的 UUIDv7，记在用量上';
COMMENT ON COLUMN meter_rates.meter_code IS '计量项（meters.code），无外键';
COMMENT ON COLUMN meter_rates.tier_level IS '只用于计量项档位组里这个级别的用户；NULL 表示通用费率';
COMMENT ON COLUMN meter_rates.credits IS '每 per_units 个单位扣多少点';
COMMENT ON COLUMN meter_rates.per_units IS '计价单位数';
COMMENT ON COLUMN meter_rates.effective_from IS '生效时间';
COMMENT ON COLUMN meter_rates.created_at IS '创建时间';

CREATE TABLE orders (
    id UUID,
    user_id UUID NOT NULL,
    product_id UUID NOT NULL,
    product_code TEXT NOT NULL,
    listing_id UUID NOT NULL,
    channel TEXT NOT NULL,
    channel_app TEXT NOT NULL DEFAULT '',
    quantity BIGINT NOT NULL,
    list_amount_cents BIGINT NOT NULL,
    amount_cents BIGINT NOT NULL,
    currency TEXT NOT NULL,
    status TEXT NOT NULL,
    channel_txn_id TEXT NOT NULL DEFAULT '',
    payment_scene TEXT NOT NULL DEFAULT '',
    client_payload JSONB,
    client_payload_expires_at TIMESTAMPTZ,
    idempotency_key TEXT NOT NULL,
    client_platform TEXT NOT NULL DEFAULT '',
    client_version TEXT NOT NULL DEFAULT '',
    expires_at TIMESTAMPTZ NOT NULL,
    paid_at TIMESTAMPTZ,
    closed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_orders PRIMARY KEY (id),
    CONSTRAINT uk_orders_user_id_idempotency_key UNIQUE (user_id, idempotency_key),
    CONSTRAINT ck_orders_quantity CHECK (quantity > 0),
    CONSTRAINT ck_orders_amount_cents CHECK (amount_cents >= 0)
);

-- 渠道交易只能入账到一笔订单；支付前没有交易号（空串），不受约束。
CREATE UNIQUE INDEX uk_orders_channel_txn_id ON orders (channel, channel_txn_id) WHERE channel_txn_id <> '';
-- 用户的订单列表：WHERE user_id = $1 ORDER BY created_at DESC, id DESC；买断商品是否已拥有也按 user_id 查。
CREATE INDEX idx_orders_user_id_created_at_id ON orders (user_id, created_at DESC, id DESC);
-- 关单扫描：WHERE status = 'pending' AND expires_at <= $1 ORDER BY expires_at, id。
CREATE INDEX idx_orders_expires_at_id ON orders (expires_at, id) WHERE status = 'pending';

COMMENT ON TABLE orders IS '订单：一单一渠道一个商品；变为 paid 的同一事务里发放权益。财务记录，用户注销后保留';
COMMENT ON COLUMN orders.id IS '订单 ID，应用层生成的 UUIDv7；对外订单号是它的 Crockford Base32 写法';
COMMENT ON COLUMN orders.user_id IS '下单用户（users.id），无外键';
COMMENT ON COLUMN orders.product_id IS '商品（products.id），无外键';
COMMENT ON COLUMN orders.product_code IS '下单时的商品编码，冗余便于对账';
COMMENT ON COLUMN orders.listing_id IS '上架项（product_listings.id），无外键';
COMMENT ON COLUMN orders.channel IS '渠道';
COMMENT ON COLUMN orders.channel_app IS '渠道里的应用：按支付场景选的（如微信 appid），或上架项上的；重新预下单和入账核对都用它，渠道不区分应用时为空串';
COMMENT ON COLUMN orders.quantity IS '件数：加油包的件数，月卡的计费周期数';
COMMENT ON COLUMN orders.list_amount_cents IS '原价 × 件数，最小货币单位';
COMMENT ON COLUMN orders.amount_cents IS '下单金额，最小货币单位，只来自服务端';
COMMENT ON COLUMN orders.currency IS 'ISO 4217 币种代码';
COMMENT ON COLUMN orders.status IS '状态：pending（待支付）、paid（已支付）、closed（已关闭）';
COMMENT ON COLUMN orders.channel_txn_id IS '渠道交易号，支付成功时写入；未支付为空串';
COMMENT ON COLUMN orders.payment_scene IS '下单时解析出的支付场景（如微信支付的 native、h5、jsapi、app），参与幂等比较；没有场景之分的渠道为空串';
COMMENT ON COLUMN orders.client_payload IS '给客户端调起支付的参数；NULL 表示还没有预下单成功';
COMMENT ON COLUMN orders.client_payload_expires_at IS '调起参数的有效期，过期后同一个 Idempotency-Key 重试时重新预下单；NULL 表示还没有预下单成功';
COMMENT ON COLUMN orders.idempotency_key IS '客户端的 Idempotency-Key，同一用户内唯一';
COMMENT ON COLUMN orders.client_platform IS '下单的端（X-Client-Platform），只用于统计';
COMMENT ON COLUMN orders.client_version IS '下单的客户端版本，只用于统计';
COMMENT ON COLUMN orders.expires_at IS 'pending 订单的有效期';
COMMENT ON COLUMN orders.paid_at IS '支付时间（渠道回传）；NULL 表示未支付';
COMMENT ON COLUMN orders.closed_at IS '关单时间；NULL 表示未关闭';
COMMENT ON COLUMN orders.created_at IS '下单时间';
COMMENT ON COLUMN orders.updated_at IS '最后修改时间';

CREATE TABLE channel_notifications (
    id UUID,
    channel TEXT NOT NULL,
    notification_id TEXT NOT NULL,
    order_number TEXT NOT NULL DEFAULT '',
    payment JSONB,
    status TEXT NOT NULL,
    error TEXT NOT NULL DEFAULT '',
    received_at TIMESTAMPTZ NOT NULL,
    processed_at TIMESTAMPTZ,
    CONSTRAINT pk_channel_notifications PRIMARY KEY (id),
    CONSTRAINT uk_channel_notifications_channel_notification_id UNIQUE (channel, notification_id)
);

-- 清理处理完的通知：WHERE status = 'done' AND processed_at < $1。
CREATE INDEX idx_channel_notifications_processed_at ON channel_notifications (processed_at) WHERE status = 'done';

COMMENT ON TABLE channel_notifications IS '渠道通知收件箱：验签通过后先落库再应答，worker 按它与本地订单对齐';
COMMENT ON COLUMN channel_notifications.id IS '收件箱记录 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN channel_notifications.channel IS '渠道';
COMMENT ON COLUMN channel_notifications.notification_id IS '渠道给这条通知的唯一标识，同一渠道内去重';
COMMENT ON COLUMN channel_notifications.order_number IS '通知里的我方对外订单号';
COMMENT ON COLUMN channel_notifications.payment IS '支付成功时渠道确认的支付（交易号、金额、币种、支付时间）；其它状态为 NULL';
COMMENT ON COLUMN channel_notifications.status IS '状态：pending（待处理）、done（已对齐）、failed（需要人工处理）';
COMMENT ON COLUMN channel_notifications.error IS '进入 failed 的原因';
COMMENT ON COLUMN channel_notifications.received_at IS '收到通知的时间';
COMMENT ON COLUMN channel_notifications.processed_at IS '处理完的时间；done 的保留 180 天后清理';

CREATE TABLE entitlement_segments (
    id UUID,
    user_id UUID NOT NULL,
    type TEXT NOT NULL,
    name TEXT NOT NULL,
    level BIGINT NOT NULL,
    source_type TEXT NOT NULL,
    source_id UUID NOT NULL,
    starts_at TIMESTAMPTZ NOT NULL,
    ends_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_entitlement_segments PRIMARY KEY (id),
    CONSTRAINT ck_entitlement_segments_level CHECK (level > 0)
);

-- 计算某个权益的有效级别：WHERE user_id = $1 AND type = $2 AND name = $3。
CREATE INDEX idx_entitlement_segments_user_id_type_name ON entitlement_segments (user_id, type, name);

COMMENT ON TABLE entitlement_segments IS '档位、功能开关的有效时段，不改已经过去的部分（截断只截到不早于当前时刻，未开始的直接删除）：任何时刻的有效级别 = 覆盖该时刻的时段里最高的 level';
COMMENT ON COLUMN entitlement_segments.id IS '时段 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN entitlement_segments.user_id IS '用户（users.id），无外键';
COMMENT ON COLUMN entitlement_segments.type IS '种类：tier（档位）、feature（功能开关）';
COMMENT ON COLUMN entitlement_segments.name IS '档位组（如 plan）或功能 key';
COMMENT ON COLUMN entitlement_segments.level IS '档位级别；功能开关为 1';
COMMENT ON COLUMN entitlement_segments.source_type IS '来源：order（订单）；以后还有 subscription、grant';
COMMENT ON COLUMN entitlement_segments.source_id IS '来源对象的 ID，无外键';
COMMENT ON COLUMN entitlement_segments.starts_at IS '开始时间';
COMMENT ON COLUMN entitlement_segments.ends_at IS '结束时间（不含）；NULL 表示永久';
COMMENT ON COLUMN entitlement_segments.created_at IS '写入时间';

CREATE TABLE entitlement_states (
    user_id UUID NOT NULL,
    type TEXT NOT NULL,
    name TEXT NOT NULL,
    level BIGINT NOT NULL DEFAULT 0,
    valid_until TIMESTAMPTZ,
    version BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_entitlement_states PRIMARY KEY (user_id, type, name)
);

-- 定时任务找需要重新计算的快照：WHERE valid_until <= now()。
CREATE INDEX idx_entitlement_states_valid_until ON entitlement_states (valid_until) WHERE valid_until IS NOT NULL;

COMMENT ON TABLE entitlement_states IS '权益快照：每个用户每个档位组、功能开关当前的有效级别；级别变化时发布 billing_entitlement_changed';
COMMENT ON COLUMN entitlement_states.user_id IS '用户（users.id），无外键';
COMMENT ON COLUMN entitlement_states.type IS '种类：tier、feature';
COMMENT ON COLUMN entitlement_states.name IS '档位组或功能 key';
COMMENT ON COLUMN entitlement_states.level IS '当前有效级别，0 表示没有';
COMMENT ON COLUMN entitlement_states.valid_until IS '没有新数据时结果最晚到什么时候会变；NULL 表示不会因时间而变';
COMMENT ON COLUMN entitlement_states.version IS '级别每次变化加 1，事件里带上它，消费方丢弃旧版本';
COMMENT ON COLUMN entitlement_states.created_at IS '创建时间';
COMMENT ON COLUMN entitlement_states.updated_at IS '最后修改时间';

CREATE TABLE quota_allowances (
    id UUID,
    user_id UUID NOT NULL,
    key TEXT NOT NULL,
    amount BIGINT NOT NULL,
    per TEXT NOT NULL,
    source_type TEXT NOT NULL,
    source_id UUID NOT NULL,
    anchor_at TIMESTAMPTZ NOT NULL,
    issued BIGINT NOT NULL DEFAULT 0,
    next_at TIMESTAMPTZ NOT NULL,
    ends_at TIMESTAMPTZ NOT NULL,
    suspended BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_quota_allowances PRIMARY KEY (id),
    CONSTRAINT uk_quota_allowances_source_type_source_id_key UNIQUE (source_type, source_id, key),
    CONSTRAINT ck_quota_allowances_amount CHECK (amount > 0)
);

-- 定时任务找到期的计划：WHERE NOT suspended AND next_at <= now() AND next_at < ends_at。
CREATE INDEX idx_quota_allowances_next_at ON quota_allowances (next_at) WHERE NOT suspended;
-- 注销清理和每日清扫按 user_id 找全部的计划。
CREATE INDEX idx_quota_allowances_user_id ON quota_allowances (user_id);

COMMENT ON TABLE quota_allowances IS '周期发放计划：每张月卡（以后还有订阅）里带 per 的额度各一条，时间范围与它的档位时段相同，每个额度周期发一个桶';
COMMENT ON COLUMN quota_allowances.id IS '计划 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN quota_allowances.user_id IS '用户（users.id），无外键';
COMMENT ON COLUMN quota_allowances.key IS '额度 key，如 credits';
COMMENT ON COLUMN quota_allowances.amount IS '每个周期发多少';
COMMENT ON COLUMN quota_allowances.per IS '额度周期（ISO 8601，如 P1M）';
COMMENT ON COLUMN quota_allowances.source_type IS '来源：order（月卡）；以后还有 subscription、grant';
COMMENT ON COLUMN quota_allowances.source_id IS '来源对象的 ID，无外键';
COMMENT ON COLUMN quota_allowances.anchor_at IS '锚点：第 n 个周期从 anchor_at + n × per 开始（月份按锚点日对齐，没有该日取月末）';
COMMENT ON COLUMN quota_allowances.issued IS '已发放的周期数';
COMMENT ON COLUMN quota_allowances.next_at IS '下一个周期的起点，等于 anchor_at + issued × per';
COMMENT ON COLUMN quota_allowances.ends_at IS '计划结束（不含），等于来源的档位时段的结束';
COMMENT ON COLUMN quota_allowances.suspended IS '暂停发放';
COMMENT ON COLUMN quota_allowances.created_at IS '创建时间';
COMMENT ON COLUMN quota_allowances.updated_at IS '最后修改时间';

CREATE TABLE quota_buckets (
    id UUID,
    user_id UUID NOT NULL,
    key TEXT NOT NULL,
    kind TEXT NOT NULL,
    source_type TEXT NOT NULL,
    source_id UUID NOT NULL,
    period_start TIMESTAMPTZ,
    granted BIGINT NOT NULL,
    remaining BIGINT NOT NULL,
    starts_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ,
    frozen_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_quota_buckets PRIMARY KEY (id),
    CONSTRAINT ck_quota_buckets_remaining CHECK (remaining >= 0 AND remaining <= granted)
);

-- 同一计划的同一周期只发一次；一次性的桶没有 period_start，不受约束。
CREATE UNIQUE INDEX uk_quota_buckets_source_id_period_start ON quota_buckets (source_id, period_start) WHERE period_start IS NOT NULL;
-- 扣减、余额只看还有剩余的桶：WHERE user_id = $1 [AND key = $2] AND remaining > 0 AND revoked_at IS NULL。
CREATE INDEX idx_quota_buckets_user_id_key ON quota_buckets (user_id, key) WHERE remaining > 0 AND revoked_at IS NULL;
-- 注销清理和每日清扫按 user_id 找全部的桶（含已用完的）。
CREATE INDEX idx_quota_buckets_user_id ON quota_buckets (user_id);

COMMENT ON TABLE quota_buckets IS '额度桶：每笔发放一个；扣减按到期先后、种类（period、addon、topup）、发放先后';
COMMENT ON COLUMN quota_buckets.id IS '桶 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN quota_buckets.user_id IS '用户（users.id），无外键';
COMMENT ON COLUMN quota_buckets.key IS '额度 key，如 credits';
COMMENT ON COLUMN quota_buckets.kind IS '种类：period（周期额度）、addon（加油包）、topup（预充值，永不过期）';
COMMENT ON COLUMN quota_buckets.source_type IS '来源：周期额度是 allowance（source_id 指向发放计划），一次性的额度是产生它的来源 order（以后还有 grant）';
COMMENT ON COLUMN quota_buckets.source_id IS '来源对象的 ID，无外键';
COMMENT ON COLUMN quota_buckets.period_start IS '周期额度的周期起点；一次性的桶为 NULL';
COMMENT ON COLUMN quota_buckets.granted IS '发放量';
COMMENT ON COLUMN quota_buckets.remaining IS '剩余量';
COMMENT ON COLUMN quota_buckets.starts_at IS '开始可用的时间';
COMMENT ON COLUMN quota_buckets.expires_at IS '到期时间（不含）；NULL 表示永久';
COMMENT ON COLUMN quota_buckets.frozen_at IS '冻结时间，冻结前发生的用量仍可扣；NULL 表示未冻结';
COMMENT ON COLUMN quota_buckets.revoked_at IS '退款回收的时间；NULL 表示未回收';
COMMENT ON COLUMN quota_buckets.created_at IS '发放时间';
COMMENT ON COLUMN quota_buckets.updated_at IS '最后修改时间';

CREATE TABLE quota_usages (
    usage_id UUID,
    user_id UUID NOT NULL,
    key TEXT NOT NULL,
    meter TEXT NOT NULL,
    quantity BIGINT NOT NULL,
    rate_id UUID NOT NULL,
    amount BIGINT NOT NULL,
    overdraft BIGINT NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_quota_usages PRIMARY KEY (usage_id),
    CONSTRAINT ck_quota_usages_quantity CHECK (quantity > 0)
);

-- 用户的扣减记录：WHERE user_id = $1 ORDER BY created_at DESC, usage_id DESC。
CREATE INDEX idx_quota_usages_user_id_created_at_usage_id ON quota_usages (user_id, created_at DESC, usage_id DESC);

COMMENT ON TABLE quota_usages IS '已扣减的用量，usage_id 是业务方生成的幂等键。财务记录，用户注销后保留';
COMMENT ON COLUMN quota_usages.usage_id IS '业务方生成的用量 ID，重复投递只扣一次';
COMMENT ON COLUMN quota_usages.user_id IS '用户（users.id），无外键';
COMMENT ON COLUMN quota_usages.key IS '扣的额度 key';
COMMENT ON COLUMN quota_usages.meter IS '计量项编码';
COMMENT ON COLUMN quota_usages.quantity IS '业务上报的原始用量，单位由计量项定义';
COMMENT ON COLUMN quota_usages.rate_id IS '计价使用的费率（meter_rates.id），无外键';
COMMENT ON COLUMN quota_usages.amount IS '计价后要扣的点数';
COMMENT ON COLUMN quota_usages.overdraft IS '扣减时桶不够、记为欠额的点数';
COMMENT ON COLUMN quota_usages.occurred_at IS '用量发生的时刻：按它选费率和桶';
COMMENT ON COLUMN quota_usages.created_at IS '扣减时间';

CREATE TABLE quota_allocations (
    usage_id UUID NOT NULL,
    bucket_id UUID NOT NULL,
    amount BIGINT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_quota_allocations PRIMARY KEY (usage_id, bucket_id),
    CONSTRAINT ck_quota_allocations_amount CHECK (amount > 0)
);

COMMENT ON TABLE quota_allocations IS '扣减明细：一笔用量从哪些桶各扣了多少；欠额被新桶抵扣时也记一条';
COMMENT ON COLUMN quota_allocations.usage_id IS '用量（quota_usages.usage_id），无外键';
COMMENT ON COLUMN quota_allocations.bucket_id IS '桶（quota_buckets.id），无外键';
COMMENT ON COLUMN quota_allocations.amount IS '扣了多少点';
COMMENT ON COLUMN quota_allocations.created_at IS '扣减时间';

CREATE TABLE quota_debts (
    usage_id UUID,
    user_id UUID NOT NULL,
    key TEXT NOT NULL,
    amount BIGINT NOT NULL,
    remaining BIGINT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_quota_debts PRIMARY KEY (usage_id),
    CONSTRAINT ck_quota_debts_remaining CHECK (remaining >= 0 AND remaining <= amount)
);

-- 入账时按先后抵扣：WHERE user_id = $1 AND key = $2 AND remaining > 0 ORDER BY created_at；注销清理也按 user_id。
CREATE INDEX idx_quota_debts_user_id_key_created_at ON quota_debts (user_id, key, created_at);

COMMENT ON TABLE quota_debts IS '欠额：用量扣减时桶不够的部分，该用户该 key 任何新桶入账时先抵扣';
COMMENT ON COLUMN quota_debts.usage_id IS '产生欠额的用量（quota_usages.usage_id）';
COMMENT ON COLUMN quota_debts.user_id IS '用户（users.id），无外键';
COMMENT ON COLUMN quota_debts.key IS '额度 key';
COMMENT ON COLUMN quota_debts.amount IS '欠额';
COMMENT ON COLUMN quota_debts.remaining IS '未抵扣的部分';
COMMENT ON COLUMN quota_debts.created_at IS '产生时间';
COMMENT ON COLUMN quota_debts.updated_at IS '最后修改时间';
