-- billing 的全部表：会员商品、订单与支付、会员时长与时段、快照、变动记录、授予与兑换码、优惠。
-- 枚举列按 docs/agents/database.md 用 text + 代码常量，取值写进列注释。

CREATE TABLE products (
    id UUID,
    code TEXT NOT NULL,
    kind TEXT NOT NULL,
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    level BIGINT NOT NULL,
    duration TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    version BIGINT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_products PRIMARY KEY (id),
    CONSTRAINT uk_products_code UNIQUE (code),
    CONSTRAINT ck_products_level CHECK (level > 0)
);

-- 商品只有几十个，后台列表全表排序即可，不建排序索引。

COMMENT ON TABLE products IS '会员商品：渠道无关，价格在上架项上；会员卡是级别 + 时长，订阅是级别';
COMMENT ON COLUMN products.id IS '商品 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN products.code IS '稳定的业务编码，如 pro_monthly，发布后不能改';
COMMENT ON COLUMN products.kind IS '商品类型：membership_card（会员卡，一次性付费）、subscription（自动续费订阅）';
COMMENT ON COLUMN products.title IS '名称，展示用';
COMMENT ON COLUMN products.description IS '说明，展示用';
COMMENT ON COLUMN products.level IS '会员级别（业务登记的 1 到 3）；发布后不能改';
COMMENT ON COLUMN products.duration IS '会员卡每件的时长（ISO 8601，如 P1M、P1Y）；订阅为空串（周期由商店决定）；发布后不能改';
COMMENT ON COLUMN products.status IS '状态：draft（草稿）、active（已发布）、archived（已归档：停止售卖）';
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
    amount_cents BIGINT NOT NULL DEFAULT 0,
    audience JSONB NOT NULL DEFAULT '{}'::jsonb,
    starts_at TIMESTAMPTZ,
    ends_at TIMESTAMPTZ,
    sort BIGINT NOT NULL DEFAULT 0,
    status TEXT NOT NULL,
    version BIGINT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_product_listings PRIMARY KEY (id),
    CONSTRAINT ck_product_listings_amount_cents CHECK (amount_cents > 0 OR (price_source = 'channel' AND amount_cents = 0))
);

-- 同一渠道商品只对应一个上架项；我方定价的渠道没有渠道商品标识（external_key 为空），不受约束。
CREATE UNIQUE INDEX uk_product_listings_channel_channel_app_external_key ON product_listings (channel, channel_app, external_key) WHERE external_key <> '';
-- 后台按商品列上架项：WHERE product_id = $1。商品列表读全部 active 的上架项，表很小，不另建索引。
CREATE INDEX idx_product_listings_product_id ON product_listings (product_id);

COMMENT ON TABLE product_listings IS '上架项：商品在某个渠道、对某些端可见，带一个按项目币种（BILLING_CURRENCY）的价格';
COMMENT ON COLUMN product_listings.id IS '上架项 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN product_listings.product_id IS '商品（products.id），无外键';
COMMENT ON COLUMN product_listings.channel IS '渠道：wechatpay、alipay 等，由渠道适配层定义';
COMMENT ON COLUMN product_listings.channel_app IS '渠道里的应用（如微信 appid）；渠道只有一个应用时为空串';
COMMENT ON COLUMN product_listings.external_ref IS '渠道里的商品标识，如 Apple {productId}；我方定价的渠道为 {}';
COMMENT ON COLUMN product_listings.external_key IS 'external_ref 的规范化写法（按键排序的 k=v，以 & 连接），用于唯一约束';
COMMENT ON COLUMN product_listings.price_source IS '价格由谁决定：merchant（我方定价）、channel（渠道定价，价格只是参考价）';
COMMENT ON COLUMN product_listings.amount_cents IS '价格，项目币种的最小货币单位：我方定价时就是下单单价；渠道定价时是参考价，0 表示没有';
COMMENT ON COLUMN product_listings.audience IS '对哪些客户端可见，条件 {platforms, os, min_version, max_version}；空对象表示不限';
COMMENT ON COLUMN product_listings.starts_at IS '上架时间；NULL 表示不限';
COMMENT ON COLUMN product_listings.ends_at IS '下架时间（不含）；NULL 表示不限';
COMMENT ON COLUMN product_listings.sort IS '排序，小的在前';
COMMENT ON COLUMN product_listings.status IS '状态：draft、active、archived';
COMMENT ON COLUMN product_listings.version IS '后台编辑的乐观锁版本，每次修改加 1';
COMMENT ON COLUMN product_listings.created_at IS '创建时间';
COMMENT ON COLUMN product_listings.updated_at IS '最后修改时间';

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
    fulfillment TEXT NOT NULL DEFAULT '',
    delivery_confirmed_at TIMESTAMPTZ,
    channel_txn_id TEXT NOT NULL DEFAULT '',
    payment_scene TEXT NOT NULL DEFAULT '',
    payer TEXT NOT NULL DEFAULT '',
    check_attempts INT NOT NULL DEFAULT 0,
    next_check_at TIMESTAMPTZ,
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
    CONSTRAINT ck_orders_refunded_cents CHECK (refunded_cents >= 0 AND refunded_cents <= amount_cents),
    CONSTRAINT ck_orders_fulfillment CHECK (fulfillment IN ('', 'delivered', 'undeliverable') AND (fulfillment = '' OR status = 'paid')),
    CONSTRAINT ck_orders_delivery_confirmed_at CHECK (delivery_confirmed_at IS NULL OR fulfillment = 'delivered')
);

-- 渠道交易只能入账到一笔订单；支付前没有交易号（空串），不受约束。
CREATE UNIQUE INDEX uk_orders_channel_txn_id ON orders (channel, channel_txn_id) WHERE channel_txn_id <> '';
-- 用户的订单列表：WHERE user_id = $1 ORDER BY created_at DESC, id DESC。
CREATE INDEX idx_orders_user_id_created_at_id ON orders (user_id, created_at DESC, id DESC);
-- 关单扫描：WHERE status = 'pending' AND expires_at <= $1 ORDER BY expires_at, id。
CREATE INDEX idx_orders_expires_at_id ON orders (expires_at, id) WHERE status = 'pending';
CREATE INDEX idx_orders_channel_paid_at_unconfirmed ON orders (channel, paid_at, id) WHERE fulfillment = 'delivered' AND delivery_confirmed_at IS NULL;

COMMENT ON TABLE orders IS '订单：一单一渠道一个商品；变为 paid 的同一事务里发放权益。财务记录，用户注销后保留';
COMMENT ON COLUMN orders.id IS '订单 ID，应用层生成的 UUIDv7；对外订单号是它的 Crockford Base32 写法';
COMMENT ON COLUMN orders.user_id IS '下单用户（users.id），无外键';
COMMENT ON COLUMN orders.product_id IS '商品（products.id），无外键';
COMMENT ON COLUMN orders.product_code IS '下单时的商品编码，冗余便于对账';
COMMENT ON COLUMN orders.listing_id IS '上架项（product_listings.id），无外键';
COMMENT ON COLUMN orders.kind IS '类型：purchase（购买）、renewal（商店订阅续费）';
COMMENT ON COLUMN orders.channel IS '渠道';
COMMENT ON COLUMN orders.channel_app IS '渠道里的应用：按支付场景选的（如微信 appid），或上架项上的；重新预下单和入账核对都用它，渠道不区分应用时为空串';
COMMENT ON COLUMN orders.quantity IS '件数：会员卡一次买几件（时长 = 件数 × 每件时长）；订阅订单是 1';
COMMENT ON COLUMN orders.list_amount_cents IS '原价 × 件数，最小货币单位';
COMMENT ON COLUMN orders.amount_cents IS '下单金额，最小货币单位，只来自服务端：原价 × 件数 − 优惠';
COMMENT ON COLUMN orders.discount_cents IS '优惠减了多少；没有优惠为 0';
COMMENT ON COLUMN orders.promotion_id IS '这单用的优惠（promotions.id），无外键；没有优惠为 NULL';
COMMENT ON COLUMN orders.promotion_code IS '下单时输入的优惠码（大写），参与幂等比较；自动适用的优惠为空串';
COMMENT ON COLUMN orders.refunded_cents IS '已成功退款的累计金额，退款成功的同一事务里累加';
COMMENT ON COLUMN orders.currency IS 'ISO 4217 币种代码';
COMMENT ON COLUMN orders.status IS '状态：pending（待支付）、paid（已支付）、closed（已关闭）';
COMMENT ON COLUMN orders.fulfillment IS '入账时的发放结果，与 paid 同一次写入：delivered（已发放）、undeliverable（不满足资格未发放，已发起退款或记待处理）；未入账和商店订阅订单为空串';
COMMENT ON COLUMN orders.delivery_confirmed_at IS '查单核实渠道已记为发货的时刻，只对要求确认发货的渠道（如小程序虚拟支付）有值';
COMMENT ON COLUMN orders.check_attempts IS '定时任务取出这笔订单入队向渠道核对（过期关单、确认发货）的次数，入账时清零';
COMMENT ON COLUMN orders.next_check_at IS '下次可再被定时任务取出的时刻（按次数退避）；为空表示到期就处理';
COMMENT ON COLUMN orders.payer IS '渠道预下单时核对过的付款人标识（如小程序 openid），查单、确认发货用；不需要的渠道为空串';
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
COMMENT ON COLUMN payment_issues.kind IS '种类：notification_failed（通知处理失败：金额不符、重复支付、找不到订单等）、payment_mismatch（查单或关单扫描查到金额不符）、duplicate_payment（订单已被另一笔交易支付）、ineligible_payment（入账时不满足购买资格，已自动退款）、refund_failed、refund_blocked（商户在渠道的余额不足，补足后自动用原单号重试）、refund_abnormal、refund_unavailable（要退款但渠道不能退）、order_check_failed（定时任务多次取出核对订单仍没对齐，仍在退避重试）';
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
    level BIGINT NOT NULL,
    duration TEXT NOT NULL,
    staff_id UUID,
    reason TEXT NOT NULL DEFAULT '',
    idempotency_key TEXT NOT NULL DEFAULT '',
    revoked_at TIMESTAMPTZ,
    revoked_by UUID,
    revoke_reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_awards PRIMARY KEY (id),
    CONSTRAINT ck_awards_level CHECK (level > 0)
);

-- 每人只能领一次免费试用（含已收回的），并发领取只成功一次；判断领没领过、后台的领取人数也走它。
CREATE UNIQUE INDEX uk_awards_user_id_trial ON awards (user_id) WHERE source = 'trial';
-- 员工发放按员工和请求幂等键去重；试用、兑换没有员工和 Key，不受这个索引影响。
CREATE UNIQUE INDEX uk_awards_staff_id_idempotency_key ON awards (staff_id, idempotency_key) NULLS NOT DISTINCT WHERE idempotency_key <> '';
-- 用户的授予记录（后台）：WHERE user_id = $1 ORDER BY created_at DESC, id DESC。
CREATE INDEX idx_awards_user_id_created_at_id ON awards (user_id, created_at DESC, id DESC);

COMMENT ON TABLE awards IS '不经支付的授予：直接给级别 + 时长（一份会员时长，来源 award），没有金额；可以收回。用户注销后保留记录（试用只能一次）';
COMMENT ON COLUMN awards.id IS '授予 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN awards.user_id IS '用户（users.id），无外键';
COMMENT ON COLUMN awards.source IS '来源：trial（免费试用）、redeem（兑换码）、admin（运营发放）、compensation（故障补偿）、business（业务模块请求的发放）';
COMMENT ON COLUMN awards.source_ref IS '来源对象：兑换码批次 ID；没有时为空串';
COMMENT ON COLUMN awards.level IS '会员级别';
COMMENT ON COLUMN awards.duration IS '时长（ISO 8601，如 P7D、P1M），不超过 P10Y';
COMMENT ON COLUMN awards.staff_id IS '发放的员工（staff_users.id），无外键；不是员工发放的为 NULL';
COMMENT ON COLUMN awards.reason IS '发放原因，给人看';
COMMENT ON COLUMN awards.idempotency_key IS '员工发放的幂等键，业务发放是业务给的 grant_id；试用、兑换为空串';
COMMENT ON COLUMN awards.revoked_at IS '收回时间；NULL 表示没有收回';
COMMENT ON COLUMN awards.revoked_by IS '收回的员工（staff_users.id），无外键';
COMMENT ON COLUMN awards.revoke_reason IS '收回原因，给人看';
COMMENT ON COLUMN awards.created_at IS '发放时间';

CREATE TABLE trials (
    id SMALLINT NOT NULL DEFAULT 1,
    enabled BOOLEAN NOT NULL,
    level BIGINT NOT NULL,
    duration TEXT NOT NULL,
    conditions JSONB NOT NULL DEFAULT '{}'::jsonb,
    version BIGINT NOT NULL DEFAULT 1,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_trials PRIMARY KEY (id),
    CONSTRAINT ck_trials_id CHECK (id = 1)
);

COMMENT ON TABLE trials IS '免费试用的设置，全项目一行（保存用 upsert）：只给现在没有会员、没有订阅、没领过的用户；每人只能领一次（awards 的唯一索引）';
COMMENT ON COLUMN trials.id IS '固定为 1';
COMMENT ON COLUMN trials.enabled IS '是否启用；停用后不能再领，已领取的不受影响';
COMMENT ON COLUMN trials.level IS '试用的会员级别；没设置过时为 0';
COMMENT ON COLUMN trials.duration IS '试用时长（ISO 8601，如 P3D），不超过 P10Y';
COMMENT ON COLUMN trials.conditions IS '谁能领，条件 {rules}：业务登记的资格规则名；空对象表示不限';
COMMENT ON COLUMN trials.version IS '后台编辑的乐观锁版本，每次修改加 1';
COMMENT ON COLUMN trials.updated_at IS '最后修改时间';

CREATE TABLE redeem_batches (
    id UUID,
    name TEXT NOT NULL,
    purpose TEXT NOT NULL,
    level BIGINT NOT NULL,
    duration TEXT NOT NULL,
    code_count BIGINT NOT NULL,
    once_per_user BOOLEAN NOT NULL,
    starts_at TIMESTAMPTZ,
    expires_at TIMESTAMPTZ,
    settle_price_cents BIGINT NOT NULL DEFAULT 0,
    status TEXT NOT NULL,
    created_by UUID,
    idempotency_key TEXT NOT NULL DEFAULT '',
    voided_by UUID,
    void_reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_redeem_batches PRIMARY KEY (id),
    CONSTRAINT ck_redeem_batches_level CHECK (level > 0),
    CONSTRAINT ck_redeem_batches_code_count CHECK (code_count > 0)
);

-- 后台批次列表按创建时间倒序分页。
CREATE INDEX idx_redeem_batches_created_at_id ON redeem_batches (created_at DESC, id DESC);
CREATE UNIQUE INDEX uk_redeem_batches_created_by_idempotency_key ON redeem_batches (created_by, idempotency_key) WHERE idempotency_key <> '';

COMMENT ON TABLE redeem_batches IS '兑换码批次：每个码兑换一次，得到一份级别 + 时长的授予（awards.source=redeem）';
COMMENT ON COLUMN redeem_batches.id IS '批次 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN redeem_batches.name IS '批次名称，给人看';
COMMENT ON COLUMN redeem_batches.purpose IS '用途：distribution（渠道分销）、enterprise（企业采购）、campaign（活动赠送）、compensation（客服补偿），只用于统计';
COMMENT ON COLUMN redeem_batches.level IS '兑换得到的会员级别';
COMMENT ON COLUMN redeem_batches.duration IS '每个码兑换的时长（ISO 8601，如 P1M），不超过 P10Y';
COMMENT ON COLUMN redeem_batches.code_count IS '生成了多少个码';
COMMENT ON COLUMN redeem_batches.once_per_user IS '同一用户在这批里是否只能兑换一个码（记在 redeem_claims）';
COMMENT ON COLUMN redeem_batches.starts_at IS '开始兑换的时间；NULL 表示生成后立即可用';
COMMENT ON COLUMN redeem_batches.expires_at IS '过期时间；NULL 表示不过期';
COMMENT ON COLUMN redeem_batches.settle_price_cents IS '每个码的结算价，项目币种的最小货币单位，只用于报表，不计收入；0 表示没有';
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

COMMENT ON TABLE promotions IS '我方算价的优惠：下单金额 = 原价 − 每件优惠 × 件数，只用于我方定价的渠道和会员卡；一单最多一个';
COMMENT ON COLUMN promotions.id IS '优惠 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN promotions.name IS '名称，商品列表里展示';
COMMENT ON COLUMN promotions.code IS '优惠码（大写）；空串表示满足资格自动适用';
COMMENT ON COLUMN promotions.product_ids IS '适用的商品（products.id），无外键';
COMMENT ON COLUMN promotions.discount IS '减价方式 {type: percent|amount, percent, amount_cents}：amount_cents 是每件减多少，项目币种的最小货币单位';
COMMENT ON COLUMN promotions.conditions IS '谁能用，条件 {platforms, os, min_version, max_version, min_level, rules}：min_level 是会员级别下限，rules 是业务登记的资格规则名';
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

CREATE TABLE membership_terms (
    id UUID,
    user_id UUID NOT NULL,
    level BIGINT NOT NULL,
    source_type TEXT NOT NULL,
    source_id UUID NOT NULL,
    granted_at TIMESTAMPTZ NOT NULL,
    duration TEXT NOT NULL,
    count BIGINT NOT NULL,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_membership_terms PRIMARY KEY (id),
    CONSTRAINT uk_membership_terms_source_type_source_id UNIQUE (source_type, source_id),
    CONSTRAINT ck_membership_terms_level CHECK (level > 0),
    CONSTRAINT ck_membership_terms_count CHECK (count > 0)
);

-- 放置读一个用户的全部时长：WHERE user_id = $1。按来源找（退款、收回）走唯一约束。
CREATE INDEX idx_membership_terms_user_id ON membership_terms (user_id);

COMMENT ON TABLE membership_terms IS '会员时长：一笔会员卡订单或一次授予给的级别 + 时长，只存不变的事实；放在时间线哪里、还剩多少都由时段（membership_segments）推导';
COMMENT ON COLUMN membership_terms.id IS '时长 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN membership_terms.user_id IS '用户（users.id），无外键';
COMMENT ON COLUMN membership_terms.level IS '会员级别';
COMMENT ON COLUMN membership_terms.source_type IS '来源：order（会员卡订单）、award（不经支付的授予）';
COMMENT ON COLUMN membership_terms.source_id IS '订单或授予的 ID，无外键';
COMMENT ON COLUMN membership_terms.granted_at IS '原始发放时刻：同级按它排队，被打断后保留';
COMMENT ON COLUMN membership_terms.duration IS '每件的时长（ISO 8601）：原始长度是第一段的起点按日历加 duration × count，没开始过时从放置起点算';
COMMENT ON COLUMN membership_terms.count IS '件数';
COMMENT ON COLUMN membership_terms.revoked_at IS '收回时间（全额退款、后台收回、作废兑换码批次）；NULL 表示没有收回';
COMMENT ON COLUMN membership_terms.created_at IS '写入时间';
COMMENT ON COLUMN membership_terms.updated_at IS '最后修改时间';

CREATE TABLE membership_segments (
    id UUID,
    user_id UUID NOT NULL,
    level BIGINT NOT NULL,
    source_type TEXT NOT NULL,
    source_id UUID NOT NULL,
    term_id UUID,
    product_id UUID,
    starts_at TIMESTAMPTZ NOT NULL,
    ends_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_membership_segments PRIMARY KEY (id),
    CONSTRAINT ck_membership_segments_level CHECK (level > 0),
    CONSTRAINT ck_membership_segments_ends_at CHECK (ends_at >= starts_at)
);

-- 放置读一个用户的全部时段：WHERE user_id = $1；后台用户详情按开始时间倒序分页（ORDER BY starts_at DESC, id DESC）。
CREATE INDEX idx_membership_segments_user_id ON membership_segments (user_id, starts_at, id);
-- 一个来源的时段（订阅投影、收回、后台详情）：WHERE source_id = $1 AND source_type = $2。
CREATE INDEX idx_membership_segments_source_id ON membership_segments (source_id);

COMMENT ON TABLE membership_segments IS '会员时间线上的时段：会员卡时长的放置结果，或订阅按渠道状态投影的访问时段。不改已经过去的部分（截断只截到不早于当前时刻，未开始的直接删除）；会员卡时长的剩余由它的时段推导：原始长度从第一段的起点按日历算，已开始时段的起点不改';
COMMENT ON COLUMN membership_segments.id IS '时段 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN membership_segments.user_id IS '用户（users.id），无外键';
COMMENT ON COLUMN membership_segments.level IS '会员级别';
COMMENT ON COLUMN membership_segments.source_type IS '来源：order、award（会员卡时长），subscription（订阅）';
COMMENT ON COLUMN membership_segments.source_id IS '来源对象的 ID，无外键';
COMMENT ON COLUMN membership_segments.term_id IS '会员卡时长（membership_terms.id），无外键；订阅的时段为 NULL';
COMMENT ON COLUMN membership_segments.product_id IS '订阅的时段对应的订阅商品（products.id），无外键；会员卡时长的时段为 NULL';
COMMENT ON COLUMN membership_segments.starts_at IS '开始时间';
COMMENT ON COLUMN membership_segments.ends_at IS '结束时间（不含）';
COMMENT ON COLUMN membership_segments.created_at IS '写入时间';

CREATE TABLE membership_states (
    user_id UUID NOT NULL,
    level BIGINT NOT NULL DEFAULT 0,
    valid_until TIMESTAMPTZ,
    version BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_membership_states PRIMARY KEY (user_id)
);

-- 定时任务找需要重排的快照：WHERE valid_until <= now()。
CREATE INDEX idx_membership_states_valid_until ON membership_states (valid_until) WHERE valid_until IS NOT NULL;

COMMENT ON TABLE membership_states IS '会员快照：每个用户当前的级别；级别变化时发布 billing_membership_changed';
COMMENT ON COLUMN membership_states.user_id IS '用户（users.id），无外键';
COMMENT ON COLUMN membership_states.level IS '当前级别，0 表示没有会员';
COMMENT ON COLUMN membership_states.valid_until IS '没有新数据时级别最晚到什么时候会变；NULL 表示不会因时间而变';
COMMENT ON COLUMN membership_states.version IS '级别每次变化加 1，事件里带上它，消费方丢弃旧版本';
COMMENT ON COLUMN membership_states.created_at IS '创建时间';
COMMENT ON COLUMN membership_states.updated_at IS '最后修改时间';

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

CREATE TABLE membership_changes (
    id UUID,
    user_id UUID NOT NULL,
    term_id UUID NOT NULL,
    source_type TEXT NOT NULL,
    source_id UUID NOT NULL,
    level BIGINT NOT NULL,
    kind TEXT NOT NULL,
    cause TEXT NOT NULL,
    cause_id TEXT NOT NULL DEFAULT '',
    before JSONB NOT NULL DEFAULT '{}'::jsonb,
    after JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_membership_changes PRIMARY KEY (id)
);
-- 订单、授予详情按来源读，退款、订阅详情按起因读，用户详情按用户倒序分页。
CREATE INDEX idx_membership_changes_source_id ON membership_changes (source_id, created_at, id);
CREATE INDEX idx_membership_changes_cause_id ON membership_changes (cause_id, created_at, id) WHERE cause_id <> '';
CREATE INDEX idx_membership_changes_user_id ON membership_changes (user_id, created_at DESC, id DESC);
COMMENT ON TABLE membership_changes IS '权益变动记录：每条记一份受影响的会员时长（加入、截断、收回）、起因和前后位置，与改动在同一事务写入';
COMMENT ON COLUMN membership_changes.id IS '记录 ID，应用层生成的 UUIDv7';
COMMENT ON COLUMN membership_changes.user_id IS '用户（users.id），无外键';
COMMENT ON COLUMN membership_changes.term_id IS '受影响的时长（membership_terms.id），无外键';
COMMENT ON COLUMN membership_changes.source_type IS '时长的来源：order、award';
COMMENT ON COLUMN membership_changes.source_id IS '时长来源的订单或授予 ID';
COMMENT ON COLUMN membership_changes.level IS '时长的会员级别';
COMMENT ON COLUMN membership_changes.kind IS '变动：added（加入时间线）、cut（让位：截到当时，剩余回去排队）、revoked（收回）';
COMMENT ON COLUMN membership_changes.cause IS '起因：order、trial、redeem、award、subscription、refund、award_revoke、redeem_batch_void、expiry';
COMMENT ON COLUMN membership_changes.cause_id IS '起因对象的 ID（订单、授予、订阅、退款、兑换码批次）；到期没有';
COMMENT ON COLUMN membership_changes.before IS '变动前的位置 {starts_at, ends_at, remaining}；remaining 是剩余时长（纳秒）';
COMMENT ON COLUMN membership_changes.after IS '变动后的位置 {starts_at, ends_at, remaining}';
COMMENT ON COLUMN membership_changes.created_at IS '记录时间';
