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
    trial JSONB,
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
COMMENT ON COLUMN products.kind IS '商品类型：subscription（自动续费）、non_renewing（月卡等一次性时长）、consumable（消耗型商品）、non_consumable（买断）';
COMMENT ON COLUMN products.title IS '名称，展示用';
COMMENT ON COLUMN products.description IS '说明，展示用';
COMMENT ON COLUMN products.period IS '订阅、月卡的计费周期（ISO 8601，如 P1M、P1Y）；其它类型为空串';
COMMENT ON COLUMN products.grants IS '购买后给什么：[{type: tier|feature|quota, ...}]，格式见 billing 模块文档；发布后不能改';
COMMENT ON COLUMN products.purchase_requires IS '购买资格 {group, min_tier_level}；NULL 表示不限';
COMMENT ON COLUMN products.trial IS '免费试用 {duration, rules}：试用时长和业务的资格规则名；NULL 表示没有试用，只有订阅和月卡能设';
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
    version BIGINT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_meters PRIMARY KEY (code)
);

COMMENT ON TABLE meters IS '计量项：业务模块按它上报用量，billing 按费率计价后扣减额度';
COMMENT ON COLUMN meters.code IS '计量项编码，如 chat_tokens，发布后不能改';
COMMENT ON COLUMN meters.name IS '名称，展示用';
COMMENT ON COLUMN meters.unit IS '业务上报数量的单位，展示用，如"次""张"；"每千个"由费率的 per_units 表达';
COMMENT ON COLUMN meters.quota_key IS '扣哪种额度，如 credits';
COMMENT ON COLUMN meters.tier_group IS '按哪个档位组选专属费率；空串表示只有通用费率';
COMMENT ON COLUMN meters.version IS '后台编辑的乐观锁版本';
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

COMMENT ON TABLE meter_rates IS '费率版本，只追加不修改：每 per_units 个单位扣 credits 对应的额度，按用量发生时刻选 effective_from 不晚于它的最新一条';
COMMENT ON COLUMN meter_rates.id IS '费率 ID，应用层生成的 UUIDv7，记在用量上';
COMMENT ON COLUMN meter_rates.meter_code IS '计量项（meters.code），无外键';
COMMENT ON COLUMN meter_rates.tier_level IS '只用于计量项档位组里这个级别的用户；NULL 表示通用费率';
COMMENT ON COLUMN meter_rates.credits IS '每 per_units 个单位扣多少额度';
COMMENT ON COLUMN meter_rates.per_units IS '计价单位数';
COMMENT ON COLUMN meter_rates.effective_from IS '生效时间';
COMMENT ON COLUMN meter_rates.created_at IS '创建时间';

CREATE TABLE orders (
    id UUID,
    user_id UUID NOT NULL,
    product_id UUID NOT NULL,
    product_code TEXT NOT NULL,
    listing_id UUID NOT NULL,
    kind TEXT NOT NULL DEFAULT 'purchase',
    channel TEXT NOT NULL,
    channel_app TEXT NOT NULL DEFAULT '',
    quantity BIGINT NOT NULL,
    list_amount_cents BIGINT NOT NULL,
    amount_cents BIGINT NOT NULL,
    discount_cents BIGINT NOT NULL DEFAULT 0,
    promotion_id UUID,
    promotion_code TEXT NOT NULL DEFAULT '',
    refunded_cents BIGINT NOT NULL DEFAULT 0,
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
    CONSTRAINT ck_orders_amount_cents CHECK (amount_cents >= 0),
    CONSTRAINT ck_orders_discount_cents CHECK (discount_cents >= 0 AND (discount_cents = 0 OR discount_cents < list_amount_cents)),
    CONSTRAINT ck_orders_refunded_cents CHECK (refunded_cents >= 0 AND refunded_cents <= amount_cents)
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
COMMENT ON COLUMN orders.kind IS '类型：purchase（购买）、upgrade（月卡升级补差价，依赖记在 order_upgrades）';
COMMENT ON COLUMN orders.channel IS '渠道';
COMMENT ON COLUMN orders.channel_app IS '渠道里的应用：按支付场景选的（如微信 appid），或上架项上的；重新预下单和入账核对都用它，渠道不区分应用时为空串';
COMMENT ON COLUMN orders.quantity IS '件数：加油包、充值的件数，月卡的计费周期数';
COMMENT ON COLUMN orders.list_amount_cents IS '原价 × 件数，最小货币单位';
COMMENT ON COLUMN orders.amount_cents IS '下单金额，最小货币单位，只来自服务端：原价 × 件数 − 优惠；升级订单是算出的差价';
COMMENT ON COLUMN orders.discount_cents IS '优惠减了多少；没有优惠为 0';
COMMENT ON COLUMN orders.promotion_id IS '这单用的优惠（promotions.id），无外键；没有优惠为 NULL';
COMMENT ON COLUMN orders.promotion_code IS '下单时输入的优惠码（大写），参与幂等比较；自动适用的优惠为空串';
COMMENT ON COLUMN orders.refunded_cents IS '已成功退款的累计金额，退款成功的同一事务里累加';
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

CREATE TABLE order_upgrades (
    order_id UUID NOT NULL,
    card_id UUID NOT NULL,
    upgraded_id UUID NOT NULL,
    from_product_id UUID NOT NULL,
    window_start TIMESTAMPTZ NOT NULL,
    window_end TIMESTAMPTZ NOT NULL,
    periods BIGINT NOT NULL,
    amount_cents BIGINT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_order_upgrades PRIMARY KEY (order_id, card_id),
    CONSTRAINT ck_order_upgrades_periods CHECK (periods > 0),
    CONSTRAINT ck_order_upgrades_amount_cents CHECK (amount_cents >= 0)
);

-- 收回联动：有哪些升级依赖这一笔（WHERE upgraded_id = $1 AND card_id = $2）。
CREATE INDEX idx_order_upgrades_upgraded_id ON order_upgrades (upgraded_id);
-- 卡前移时一起改它上面的升级：WHERE card_id = $1。
CREATE INDEX idx_order_upgrades_card_id ON order_upgrades (card_id);

COMMENT ON TABLE order_upgrades IS '月卡升级补差价的依赖：一行对应升级订单升级的一张卡，下单时快照，入账时按它发放并校验依赖仍然有效';
COMMENT ON COLUMN order_upgrades.order_id IS '升级订单（orders.id，kind=upgrade），无外键';
COMMENT ON COLUMN order_upgrades.card_id IS '被升级的那张卡（月卡订单 orders.id），升级时段依附在它上面，无外键';
COMMENT ON COLUMN order_upgrades.upgraded_id IS '直接依赖的订单：这张卡本身，或卡上已有的更低一级的升级订单；它被收回时联动收回这一行，无外键';
COMMENT ON COLUMN order_upgrades.from_product_id IS '被升级的档位商品（upgraded_id 发放的商品）：差价、额度差都相对它算，无外键';
COMMENT ON COLUMN order_upgrades.window_start IS '这张卡的开始（卡前移时一起改）';
COMMENT ON COLUMN order_upgrades.window_end IS '这张卡的结束（卡前移时一起改）；升级时段到这里结束';
COMMENT ON COLUMN order_upgrades.periods IS '这张卡的计费周期数，差价按每个周期的价差折算';
COMMENT ON COLUMN order_upgrades.amount_cents IS '这张卡分到的差价（向上取整到分）；这张卡被收回时按剩余时长折算退款';
COMMENT ON COLUMN order_upgrades.created_at IS '下单时间';

CREATE TABLE refunds (
    id UUID,
    order_id UUID NOT NULL,
    user_id UUID NOT NULL,
    channel TEXT NOT NULL,
    amount_cents BIGINT NOT NULL,
    currency TEXT NOT NULL,
    status TEXT NOT NULL,
    initiator TEXT NOT NULL,
    staff_id UUID,
    reason TEXT NOT NULL DEFAULT '',
    note TEXT NOT NULL DEFAULT '',
    idempotency_key TEXT NOT NULL,
    channel_refund_id TEXT NOT NULL DEFAULT '',
    failure TEXT NOT NULL DEFAULT '',
    succeeded_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_refunds PRIMARY KEY (id),
    CONSTRAINT uk_refunds_order_id_idempotency_key UNIQUE (order_id, idempotency_key),
    CONSTRAINT ck_refunds_amount_cents CHECK (amount_cents > 0)
);

-- 订单的退款（可退余额、详情）：WHERE order_id = $1。唯一约束 uk_refunds_order_id_idempotency_key 的前缀已覆盖。
-- 定时对齐还没有结果的退款：WHERE status IN ('pending', 'abnormal') AND updated_at <= $1 ORDER BY updated_at, id。
CREATE INDEX idx_refunds_updated_at_id ON refunds (updated_at, id) WHERE status IN ('pending', 'abnormal');

COMMENT ON TABLE refunds IS '退款单：发起时预留金额（pending、abnormal、succeeded 合计不超过实付），成功的同一事务里收回权益。财务记录，用户注销后保留';
COMMENT ON COLUMN refunds.id IS '退款 ID，应用层生成的 UUIDv7；发给渠道的商户退款单号是它的 Crockford Base32 写法，渠道按它去重';
COMMENT ON COLUMN refunds.order_id IS '订单（orders.id），无外键';
COMMENT ON COLUMN refunds.user_id IS '订单的用户（users.id），无外键';
COMMENT ON COLUMN refunds.channel IS '渠道，与订单相同';
COMMENT ON COLUMN refunds.amount_cents IS '这次退多少，最小货币单位';
COMMENT ON COLUMN refunds.currency IS 'ISO 4217 币种代码，与订单相同';
COMMENT ON COLUMN refunds.status IS '状态：pending（已发起，等渠道结果）、succeeded（已退款）、failed（渠道拒绝或关闭，释放预留的金额）、abnormal（渠道退款异常，要人工处理，仍占用金额）';
COMMENT ON COLUMN refunds.initiator IS '发起方：staff（员工在后台发起）、system（入账时不满足资格、依赖的卡被收回时自动发起）';
COMMENT ON COLUMN refunds.staff_id IS '发起的员工（staff_users.id），无外键；系统发起时为 NULL';
COMMENT ON COLUMN refunds.reason IS '退款原因，会发给渠道，不带内部细节';
COMMENT ON COLUMN refunds.idempotency_key IS '同一订单内唯一：员工发起时是后台请求的 Idempotency-Key，系统发起时由原因推出';
COMMENT ON COLUMN refunds.channel_refund_id IS '渠道的退款单号，受理后写入';
COMMENT ON COLUMN refunds.failure IS 'failed、abnormal 的原因，给人看';
COMMENT ON COLUMN refunds.succeeded_at IS '退款成功的时间（渠道回传）；NULL 表示还没成功';
COMMENT ON COLUMN refunds.created_at IS '发起时间';
COMMENT ON COLUMN refunds.updated_at IS '最后修改时间';

CREATE TABLE payment_issues (
    id UUID,
    kind TEXT NOT NULL,
    dedupe_key TEXT NOT NULL,
    user_id UUID,
    order_id UUID,
    refund_id UUID,
    notification_id UUID,
    detail TEXT NOT NULL,
    status TEXT NOT NULL,
    resolved_by UUID,
    resolution TEXT NOT NULL DEFAULT '',
    resolved_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_payment_issues PRIMARY KEY (id),
    CONSTRAINT uk_payment_issues_dedupe_key UNIQUE (dedupe_key)
);

-- 后台的待处理列表：WHERE status = 'open' ORDER BY created_at DESC, id DESC。
CREATE INDEX idx_payment_issues_created_at_id ON payment_issues (created_at DESC, id DESC) WHERE status = 'open';
-- 订单详情里列出相关的待处理：WHERE order_id = $1。
CREATE INDEX idx_payment_issues_order_id ON payment_issues (order_id);

COMMENT ON TABLE payment_issues IS '待处理记录：钱收了但不该发放、退款没有成功等要人工处理的情况，后台列出、处理后标记';
COMMENT ON COLUMN payment_issues.id IS '记录 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN payment_issues.kind IS '种类：notification_failed（通知处理失败：金额不符、重复支付、找不到订单等）、payment_mismatch（查单或关单扫描查到金额不符）、duplicate_payment（订单已被另一笔交易支付）、ineligible_payment（入账时不满足购买资格，已自动退款）、upgrade_invalid（升级依赖的卡已失效，已自动退款）、refund_failed、refund_blocked（商户在渠道的余额不足，补足后自动用原单号重试）、refund_abnormal、refund_unavailable（要退款但渠道不能退）';
COMMENT ON COLUMN payment_issues.dedupe_key IS '去重键（种类 + 对象），同一个问题只记一条';
COMMENT ON COLUMN payment_issues.user_id IS '相关用户（users.id），无外键；不知道时为 NULL';
COMMENT ON COLUMN payment_issues.order_id IS '相关订单（orders.id），无外键';
COMMENT ON COLUMN payment_issues.refund_id IS '相关退款（refunds.id），无外键';
COMMENT ON COLUMN payment_issues.notification_id IS '相关通知（channel_notifications.id），无外键';
COMMENT ON COLUMN payment_issues.detail IS '发生了什么，给人看';
COMMENT ON COLUMN payment_issues.status IS '状态：open（待处理）、resolved（已处理）';
COMMENT ON COLUMN payment_issues.resolved_by IS '处理的员工（staff_users.id），无外键';
COMMENT ON COLUMN payment_issues.resolution IS '处理说明';
COMMENT ON COLUMN payment_issues.resolved_at IS '处理时间';
COMMENT ON COLUMN payment_issues.created_at IS '记录时间';

CREATE TABLE awards (
    id UUID,
    user_id UUID NOT NULL,
    source TEXT NOT NULL,
    source_ref TEXT NOT NULL DEFAULT '',
    product_id UUID NOT NULL,
    quantity BIGINT NOT NULL,
    duration TEXT NOT NULL DEFAULT '',
    tier_group TEXT NOT NULL DEFAULT '',
    staff_id UUID,
    reason TEXT NOT NULL DEFAULT '',
    idempotency_key TEXT NOT NULL DEFAULT '',
    revoked_at TIMESTAMPTZ,
    revoked_by UUID,
    revoke_reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_awards PRIMARY KEY (id),
    CONSTRAINT ck_awards_quantity CHECK (quantity > 0)
);

-- 同一用户在同一档位组只能试用一次（含已收回的），并发开通只成功一次；商品列表查试用过哪些组也走它。
CREATE UNIQUE INDEX uk_awards_user_id_tier_group ON awards (user_id, tier_group) WHERE source = 'trial';
-- 员工发放按员工和请求幂等键去重；试用、兑换没有员工和 Key，不受这个索引影响。
CREATE UNIQUE INDEX uk_awards_staff_id_idempotency_key ON awards (staff_id, idempotency_key) WHERE idempotency_key <> '';
-- 用户的授予记录（后台）：WHERE user_id = $1 ORDER BY created_at DESC, id DESC。
CREATE INDEX idx_awards_user_id_created_at_id ON awards (user_id, created_at DESC, id DESC);

COMMENT ON TABLE awards IS '不经支付的授予：按一个商品的 grants 发放（来源 award），没有金额；收回时一律收回。用户注销后保留记录（试用只能一次）';
COMMENT ON COLUMN awards.id IS '授予 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN awards.user_id IS '用户（users.id），无外键';
COMMENT ON COLUMN awards.source IS '来源：trial（免费试用）、redeem（兑换码）、admin（运营发放）、compensation（故障补偿）';
COMMENT ON COLUMN awards.source_ref IS '来源对象：兑换码批次 ID 等；没有时为空串';
COMMENT ON COLUMN awards.product_id IS '按哪个商品的 grants 发放（products.id），无外键';
COMMENT ON COLUMN awards.quantity IS '件数，含义与订单相同：时长型商品是几个计费周期，消耗型是几件';
COMMENT ON COLUMN awards.duration IS '只对免费试用有值：时长（如 P7D），不按商品的计费周期算';
COMMENT ON COLUMN awards.tier_group IS '只对免费试用有值：试用的档位组，同一用户同一组只能试用一次';
COMMENT ON COLUMN awards.staff_id IS '发放的员工（staff_users.id），无外键；不是员工发放的为 NULL';
COMMENT ON COLUMN awards.reason IS '发放原因，给人看';
COMMENT ON COLUMN awards.idempotency_key IS '员工发放的幂等键；试用、兑换等非员工授予为空串';
COMMENT ON COLUMN awards.revoked_at IS '收回时间；NULL 表示没有收回';
COMMENT ON COLUMN awards.revoked_by IS '收回的员工（staff_users.id），无外键';
COMMENT ON COLUMN awards.revoke_reason IS '收回原因，给人看';
COMMENT ON COLUMN awards.created_at IS '发放时间';

CREATE TABLE redeem_batches (
    id UUID,
    name TEXT NOT NULL,
    purpose TEXT NOT NULL,
    product_id UUID NOT NULL,
    quantity BIGINT NOT NULL,
    code_count BIGINT NOT NULL,
    once_per_user BOOLEAN NOT NULL,
    starts_at TIMESTAMPTZ,
    expires_at TIMESTAMPTZ,
    settle_price_cents BIGINT NOT NULL DEFAULT 0,
    settle_currency TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    created_by UUID,
    idempotency_key TEXT NOT NULL DEFAULT '',
    voided_by UUID,
    void_reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_redeem_batches PRIMARY KEY (id),
    CONSTRAINT ck_redeem_batches_quantity CHECK (quantity > 0),
    CONSTRAINT ck_redeem_batches_code_count CHECK (code_count > 0)
);

-- 后台批次列表按创建时间倒序分页。
CREATE INDEX idx_redeem_batches_created_at_id ON redeem_batches (created_at DESC, id DESC);
CREATE UNIQUE INDEX uk_redeem_batches_created_by_idempotency_key ON redeem_batches (created_by, idempotency_key) WHERE idempotency_key <> '';

COMMENT ON TABLE redeem_batches IS '兑换码批次：每个码兑换一次，得到一份 product_id × quantity 的授予（awards.source=redeem）';
COMMENT ON COLUMN redeem_batches.id IS '批次 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN redeem_batches.name IS '批次名称，给人看';
COMMENT ON COLUMN redeem_batches.purpose IS '用途：distribution（渠道分销）、enterprise（企业采购）、campaign（活动赠送）、compensation（客服补偿），只用于统计';
COMMENT ON COLUMN redeem_batches.product_id IS '兑换得到哪个商品（products.id），无外键';
COMMENT ON COLUMN redeem_batches.quantity IS '每个码兑换几个计费周期或几件';
COMMENT ON COLUMN redeem_batches.code_count IS '生成了多少个码';
COMMENT ON COLUMN redeem_batches.once_per_user IS '同一用户在这批里是否只能兑换一个码（记在 redeem_claims）';
COMMENT ON COLUMN redeem_batches.starts_at IS '开始兑换的时间；NULL 表示生成后立即可用';
COMMENT ON COLUMN redeem_batches.expires_at IS '过期时间；NULL 表示不过期';
COMMENT ON COLUMN redeem_batches.settle_price_cents IS '每个码的结算价，只用于报表，不计收入；0 表示没有';
COMMENT ON COLUMN redeem_batches.settle_currency IS '结算价的币种；没有结算价时为空串';
COMMENT ON COLUMN redeem_batches.status IS '状态：active（可兑换）、voided（已作废，没兑换的码失效）';
COMMENT ON COLUMN redeem_batches.created_by IS '生成批次的员工（staff_users.id），无外键';
COMMENT ON COLUMN redeem_batches.idempotency_key IS '新建批次的员工幂等键；重放不能再返回码明文';
COMMENT ON COLUMN redeem_batches.voided_by IS '作废批次的员工（staff_users.id），无外键';
COMMENT ON COLUMN redeem_batches.void_reason IS '作废原因，给人看';
COMMENT ON COLUMN redeem_batches.created_at IS '生成时间';
COMMENT ON COLUMN redeem_batches.updated_at IS '最后修改时间';

CREATE TABLE redeem_codes (
    code_hash TEXT,
    batch_id UUID NOT NULL,
    status TEXT NOT NULL,
    redeemed_by UUID,
    redeemed_at TIMESTAMPTZ,
    award_id UUID,
    voided_by UUID,
    void_reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_redeem_codes PRIMARY KEY (code_hash)
);

-- 作废批次、收回已兑换的授予：WHERE batch_id = $1。
CREATE INDEX idx_redeem_codes_batch_id ON redeem_codes (batch_id);

COMMENT ON TABLE redeem_codes IS '兑换码：码是持有即可用的凭证，不存明文，只存规范化后的 SHA-256；兑换用条件更新（status=unused）保证只成功一次';
COMMENT ON COLUMN redeem_codes.code_hash IS '规范化（16 位大写 Crockford Base32）后的 SHA-256，十六进制';
COMMENT ON COLUMN redeem_codes.batch_id IS '批次（redeem_batches.id），无外键';
COMMENT ON COLUMN redeem_codes.status IS '状态：unused（未兑换）、redeemed（已兑换）、voided（已作废）';
COMMENT ON COLUMN redeem_codes.redeemed_by IS '兑换的用户（users.id），无外键';
COMMENT ON COLUMN redeem_codes.redeemed_at IS '兑换时间';
COMMENT ON COLUMN redeem_codes.award_id IS '兑换产生的授予（awards.id），无外键';
COMMENT ON COLUMN redeem_codes.voided_by IS '作废单码的员工（staff_users.id），无外键；随批次作废时为 NULL';
COMMENT ON COLUMN redeem_codes.void_reason IS '单码作废原因，给人看；随批次作废时为空串';
COMMENT ON COLUMN redeem_codes.created_at IS '生成时间';
COMMENT ON COLUMN redeem_codes.updated_at IS '最后修改时间';

CREATE TABLE redeem_claims (
    batch_id UUID NOT NULL,
    user_id UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_redeem_claims PRIMARY KEY (batch_id, user_id)
);

COMMENT ON TABLE redeem_claims IS '每人限一个的批次里谁兑换过：主键冲突即已兑换过。部分唯一索引引用不了批次表上的字段，所以单独一张表';
COMMENT ON COLUMN redeem_claims.batch_id IS '批次（redeem_batches.id），无外键';
COMMENT ON COLUMN redeem_claims.user_id IS '兑换的用户（users.id），无外键';
COMMENT ON COLUMN redeem_claims.created_at IS '兑换时间';

CREATE TABLE promotions (
    id UUID,
    name TEXT NOT NULL,
    code TEXT NOT NULL DEFAULT '',
    product_ids UUID[] NOT NULL,
    discount JSONB NOT NULL,
    bonus JSONB,
    conditions JSONB NOT NULL,
    total_limit BIGINT NOT NULL DEFAULT 0,
    used BIGINT NOT NULL DEFAULT 0,
    once_per_user BOOLEAN NOT NULL,
    starts_at TIMESTAMPTZ,
    ends_at TIMESTAMPTZ,
    status TEXT NOT NULL,
    version BIGINT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_promotions PRIMARY KEY (id),
    CONSTRAINT ck_promotions_used CHECK (used >= 0)
);

-- 优惠码唯一；自动适用的优惠没有码（空串），不受约束。下单时按码找也走它。
CREATE UNIQUE INDEX uk_promotions_code ON promotions (code) WHERE code <> '';
-- 优惠只有几十个，自动适用的优惠和后台列表全表扫描即可。

COMMENT ON TABLE promotions IS '我方算价的优惠：下单金额 = 原价 − 每件优惠 × 件数，只用于我方定价的渠道；一单最多一个，升级补差价的订单不用';
COMMENT ON COLUMN promotions.id IS '优惠 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN promotions.name IS '名称，商品列表里展示';
COMMENT ON COLUMN promotions.code IS '优惠码（大写）；空串表示满足资格自动适用';
COMMENT ON COLUMN promotions.product_ids IS '适用的商品（products.id），无外键';
COMMENT ON COLUMN promotions.discount IS '减价方式 {type: percent|amount|fixed_price, percent, amounts: {币种: 分}}';
COMMENT ON COLUMN promotions.bonus IS '支付成功时另发的一次性额度 {key, amount, valid_for}；NULL 表示不送';
COMMENT ON COLUMN promotions.conditions IS '资格 {min_tier, platforms, regions, user_ids, rules}：rules 是业务登记的资格规则名';
COMMENT ON COLUMN promotions.total_limit IS '总共能用几次；0 表示不限';
COMMENT ON COLUMN promotions.used IS '已占用的次数：下单时预占（条件更新 used < total_limit），关单释放';
COMMENT ON COLUMN promotions.once_per_user IS '每人是否只能用一次（promotion_redemptions 的部分唯一索引保证）';
COMMENT ON COLUMN promotions.starts_at IS '开始时间；NULL 表示立即';
COMMENT ON COLUMN promotions.ends_at IS '结束时间；NULL 表示不结束';
COMMENT ON COLUMN promotions.status IS '状态：active（启用）、disabled（停用，已下单的不受影响）';
COMMENT ON COLUMN promotions.version IS '后台编辑的乐观锁版本，每次修改加 1';
COMMENT ON COLUMN promotions.created_at IS '创建时间';
COMMENT ON COLUMN promotions.updated_at IS '最后修改时间';

CREATE TABLE promotion_redemptions (
    order_id UUID,
    promotion_id UUID NOT NULL,
    user_id UUID NOT NULL,
    once_per_user BOOLEAN NOT NULL,
    bonus JSONB,
    status TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_promotion_redemptions PRIMARY KEY (order_id)
);

-- 每人一次：同一用户在同一优惠上最多一条没释放的占用，并发下单只成功一次；释放后可以再用。
CREATE UNIQUE INDEX uk_promotion_redemptions_promotion_id_user_id ON promotion_redemptions (promotion_id, user_id)
    WHERE once_per_user AND status <> 'released';
-- 用户占用着哪些优惠（商品列表）：WHERE user_id = $1 AND status <> 'released'。
CREATE INDEX idx_promotion_redemptions_user_id ON promotion_redemptions (user_id) WHERE status <> 'released';

COMMENT ON TABLE promotion_redemptions IS '订单对优惠的占用：下单预占，入账核销，关单释放（名额和每人一次还回去）';
COMMENT ON COLUMN promotion_redemptions.order_id IS '订单（orders.id），无外键；一单最多一个优惠';
COMMENT ON COLUMN promotion_redemptions.promotion_id IS '优惠（promotions.id），无外键';
COMMENT ON COLUMN promotion_redemptions.user_id IS '下单用户（users.id），无外键';
COMMENT ON COLUMN promotion_redemptions.once_per_user IS '冗余自 promotions.once_per_user，供部分唯一索引使用';
COMMENT ON COLUMN promotion_redemptions.bonus IS '下单时优惠的赠送额度快照 {key, amount, valid_for}，入账时按它发放；NULL 表示不送';
COMMENT ON COLUMN promotion_redemptions.status IS '状态：reserved（下单预占）、consumed（支付成功核销）、released（关单或不发放时释放）';
COMMENT ON COLUMN promotion_redemptions.created_at IS '预占时间';
COMMENT ON COLUMN promotion_redemptions.updated_at IS '最后修改时间';

CREATE TABLE channel_notifications (
    id UUID,
    channel TEXT NOT NULL,
    notification_id TEXT NOT NULL,
    order_number TEXT NOT NULL DEFAULT '',
    payment JSONB,
    refund_number TEXT NOT NULL DEFAULT '',
    refund JSONB,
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
COMMENT ON COLUMN channel_notifications.refund_number IS '退款通知里的我方退款单号；不是退款通知时为空串';
COMMENT ON COLUMN channel_notifications.refund IS '退款通知里渠道确认的退款状态；通知里没有完整状态（处理时向渠道查询）或不是退款通知时为 NULL';
COMMENT ON COLUMN channel_notifications.status IS '状态：pending（待处理）、done（已对齐）、failed（需要人工处理，同时记一条 payment_issues）';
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
    product_id UUID NOT NULL,
    card_id UUID,
    starts_at TIMESTAMPTZ NOT NULL,
    ends_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_entitlement_segments PRIMARY KEY (id),
    CONSTRAINT ck_entitlement_segments_level CHECK (level > 0)
);

-- 计算某个权益的有效级别：WHERE user_id = $1 AND type = $2 AND name = $3；退款收回时找还没开始的时段：WHERE user_id = $1
-- AND starts_at > $2（一个用户的时段不多，按 user_id 前缀过滤即可）。
CREATE INDEX idx_entitlement_segments_user_id_type_name ON entitlement_segments (user_id, type, name);
-- 退款收回一个来源的时段：WHERE source_id = $1 AND source_type = $2。
CREATE INDEX idx_entitlement_segments_source_id ON entitlement_segments (source_id);
-- 买断商品是否已拥有：WHERE user_id = $1 AND (ends_at IS NULL OR ends_at > $2)，走 user_id 前缀。

COMMENT ON TABLE entitlement_segments IS '档位、功能开关的有效时段，不改已经过去的部分（截断只截到不早于当前时刻，未开始的直接删除）：任何时刻的有效级别 = 覆盖该时刻的时段里最高的 level';
COMMENT ON COLUMN entitlement_segments.id IS '时段 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN entitlement_segments.user_id IS '用户（users.id），无外键';
COMMENT ON COLUMN entitlement_segments.type IS '种类：tier（档位）、feature（功能开关）';
COMMENT ON COLUMN entitlement_segments.name IS '档位组（如 plan）或功能 key';
COMMENT ON COLUMN entitlement_segments.level IS '档位级别；功能开关为 1';
COMMENT ON COLUMN entitlement_segments.source_type IS '来源：order（订单）、award（不经支付的授予）；订阅接入后还有 subscription';
COMMENT ON COLUMN entitlement_segments.source_id IS '来源对象的 ID，无外键';
COMMENT ON COLUMN entitlement_segments.product_id IS '发放它的商品（products.id），无外键；买断商品是否已拥有按它判断';
COMMENT ON COLUMN entitlement_segments.card_id IS '升级叠加的时段所依附的卡（月卡订单 orders.id），随这张卡收回、前移；其它时段为 NULL';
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
    card_id UUID,
    anchor_at TIMESTAMPTZ NOT NULL,
    issued BIGINT NOT NULL DEFAULT 0,
    next_at TIMESTAMPTZ NOT NULL,
    ends_at TIMESTAMPTZ NOT NULL,
    suspended BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_quota_allowances PRIMARY KEY (id),
    CONSTRAINT uk_quota_allowances_source_type_source_id_key_card_id UNIQUE NULLS NOT DISTINCT (source_type, source_id, key, card_id),
    CONSTRAINT ck_quota_allowances_amount CHECK (amount > 0)
);

-- 定时任务找到期的计划：WHERE NOT suspended AND next_at <= now() AND next_at < ends_at。
CREATE INDEX idx_quota_allowances_next_at ON quota_allowances (next_at) WHERE NOT suspended;
-- 注销清理和每日清扫按 user_id 找全部的计划。
CREATE INDEX idx_quota_allowances_user_id ON quota_allowances (user_id);

COMMENT ON TABLE quota_allowances IS '发放计划：每张月卡（以后还有订阅）里带 per 的额度各一条，时间范围与它的档位时段相同，每个额度周期发一个桶';
COMMENT ON COLUMN quota_allowances.id IS '计划 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN quota_allowances.user_id IS '用户（users.id），无外键';
COMMENT ON COLUMN quota_allowances.key IS '额度 key，如 credits';
COMMENT ON COLUMN quota_allowances.amount IS '每个周期发多少';
COMMENT ON COLUMN quota_allowances.per IS '额度周期（ISO 8601，如 P1M）';
COMMENT ON COLUMN quota_allowances.source_type IS '来源：order（月卡、升级订单）、award（授予）；订阅接入后还有 subscription';
COMMENT ON COLUMN quota_allowances.source_id IS '来源对象的 ID，无外键';
COMMENT ON COLUMN quota_allowances.card_id IS '升级订单的差额计划所依附的卡（月卡订单 orders.id）：一笔升级订单按被升级的每张卡各建一条；其它计划为 NULL';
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
    revoked_by UUID,
    revoke_reason TEXT NOT NULL DEFAULT '',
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
-- 退款收回一个来源（订单、发放计划）发的桶：WHERE source_id = ANY($1) AND source_type = $2。
CREATE INDEX idx_quota_buckets_source_id ON quota_buckets (source_id);

COMMENT ON TABLE quota_buckets IS '额度桶：每笔发放一个；扣减按到期先后、种类（period、bonus、addon、award、topup）、发放先后';
COMMENT ON COLUMN quota_buckets.id IS '桶 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN quota_buckets.user_id IS '用户（users.id），无外键';
COMMENT ON COLUMN quota_buckets.key IS '额度 key，如 credits';
COMMENT ON COLUMN quota_buckets.kind IS '种类：period（周期额度）、bonus（优惠赠送）、addon（加油包）、award（授予的一次性额度）、topup（充值，永不过期）';
COMMENT ON COLUMN quota_buckets.source_type IS '来源：周期额度是 allowance（source_id 指向发放计划），一次性的额度是产生它的来源 order（加油包、充值、优惠赠送）或 award';
COMMENT ON COLUMN quota_buckets.source_id IS '来源对象的 ID，无外键';
COMMENT ON COLUMN quota_buckets.period_start IS '周期额度的周期起点；一次性的桶为 NULL';
COMMENT ON COLUMN quota_buckets.granted IS '发放量';
COMMENT ON COLUMN quota_buckets.remaining IS '剩余量';
COMMENT ON COLUMN quota_buckets.starts_at IS '开始可用的时间';
COMMENT ON COLUMN quota_buckets.expires_at IS '到期时间（不含）；NULL 表示永久';
COMMENT ON COLUMN quota_buckets.frozen_at IS '冻结时间，冻结前发生的用量仍可扣；NULL 表示未冻结';
COMMENT ON COLUMN quota_buckets.revoked_at IS '退款收回或员工回收的时间；NULL 表示未收回';
COMMENT ON COLUMN quota_buckets.revoked_by IS '执行回收的员工（staff_users.id），无外键；系统退款收回时为 NULL';
COMMENT ON COLUMN quota_buckets.revoke_reason IS '员工回收原因，给人看';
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
COMMENT ON COLUMN quota_usages.amount IS '计价后要扣的额度';
COMMENT ON COLUMN quota_usages.overdraft IS '扣减时桶不够、记为欠额的额度数量';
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
COMMENT ON COLUMN quota_allocations.amount IS '扣减的额度';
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


-- 后台订单列表：默认按创建时间倒序；常用筛选各带时间索引。
CREATE INDEX idx_orders_created_at_id ON orders (created_at DESC, id DESC);
CREATE INDEX idx_orders_status_created_at_id ON orders (status, created_at DESC, id DESC);
CREATE INDEX idx_orders_product_id_created_at_id ON orders (product_id, created_at DESC, id DESC);
CREATE INDEX idx_orders_channel_txn_id ON orders (channel_txn_id) WHERE channel_txn_id <> '';

-- 后台收件箱按订单号、退款号和接收时间排查；卡住的通知只看 pending。
CREATE INDEX idx_channel_notifications_order_number ON channel_notifications (order_number) WHERE order_number <> '';
CREATE INDEX idx_channel_notifications_refund_number ON channel_notifications (refund_number) WHERE refund_number <> '';
CREATE INDEX idx_channel_notifications_received_at_id ON channel_notifications (received_at DESC, id DESC);
CREATE INDEX idx_channel_notifications_pending_received_at ON channel_notifications (received_at, id) WHERE status = 'pending';

COMMENT ON COLUMN refunds.note IS '员工填写的内部说明，只存库，不发给渠道';

CREATE TABLE reclaim_logs (
    id UUID,
    user_id UUID NOT NULL,
    source_type TEXT NOT NULL,
    source_id UUID NOT NULL,
    cause_type TEXT NOT NULL,
    cause_id UUID NOT NULL,
    items JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_reclaim_logs PRIMARY KEY (id)
);
CREATE INDEX idx_reclaim_logs_source_id ON reclaim_logs (source_id, created_at, id);
CREATE INDEX idx_reclaim_logs_cause_id ON reclaim_logs (cause_id, created_at, id);
CREATE INDEX idx_reclaim_logs_user_id ON reclaim_logs (user_id, created_at, id);
COMMENT ON TABLE reclaim_logs IS '收回记录：逐项保存时段、发放计划和额度桶的变化，与收回在同一事务写入';
COMMENT ON COLUMN reclaim_logs.id IS '收回记录 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN reclaim_logs.user_id IS '被收回权益的用户（users.id），无外键';
COMMENT ON COLUMN reclaim_logs.source_type IS '被收回的来源：order 或 award';
COMMENT ON COLUMN reclaim_logs.source_id IS '被收回的订单或授予 ID';
COMMENT ON COLUMN reclaim_logs.cause_type IS '原因：refund、award_revoke、bucket_revoke、redeem_batch_void';
COMMENT ON COLUMN reclaim_logs.cause_id IS '引起收回的退款、授予、桶或兑换码批次 ID';
COMMENT ON COLUMN reclaim_logs.items IS '逐项变化：时段截断、删除、前移，计划结束、删除，桶剩余变化';
COMMENT ON COLUMN reclaim_logs.created_at IS '记录时间';
