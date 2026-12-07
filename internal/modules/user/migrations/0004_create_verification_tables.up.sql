-- 验证码登录、绑定、重新验证用的临时验证码，以及发码的严格计数。
-- 枚举列（channel、purpose）按 docs/agents/database.md 用 text + 代码常量，取值写进列注释。

CREATE TABLE verification_codes (
    id UUID,
    user_id UUID,
    channel TEXT NOT NULL,
    target TEXT NOT NULL,
    purpose TEXT NOT NULL,
    code_hmac TEXT NOT NULL,
    attempts BIGINT NOT NULL DEFAULT 0,
    expires_at TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_verification_codes PRIMARY KEY (id),
    CONSTRAINT ck_verification_codes_attempts CHECK (attempts >= 0)
);

-- 发码冷却和验码都按"同一个 challenge 的最新一行"定位：login 的 challenge 是 (channel, target, purpose)，
-- bind / reauth 再加 user_id。两个索引都不带 consumed_at 条件：最新一行已消费或已锁死时，不能回退到更旧的码。
CREATE INDEX idx_verification_codes_login_latest ON verification_codes (channel, target, purpose, created_at DESC, id DESC)
    WHERE user_id IS NULL;
CREATE INDEX idx_verification_codes_user_latest ON verification_codes (user_id, channel, target, purpose, created_at DESC, id DESC)
    WHERE user_id IS NOT NULL;
-- 清理任务按过期时间删除。
CREATE INDEX idx_verification_codes_expires_at ON verification_codes (expires_at);

COMMENT ON TABLE verification_codes IS '验证码：只存 HMAC；每个 challenge 只有最新一行有效，消费或答错留痕，过期后由定时任务删除';
COMMENT ON COLUMN verification_codes.id IS '验证码行 ID，应用层生成的 UUIDv7，只在库内定位一行';
COMMENT ON COLUMN verification_codes.user_id IS '签发时的账号（users.id），无外键；login 为 NULL，bind / reauth 只能由这个账号消费';
COMMENT ON COLUMN verification_codes.channel IS '发送方式：sms';
COMMENT ON COLUMN verification_codes.target IS '接收方：sms 是 E.164 手机号';
COMMENT ON COLUMN verification_codes.purpose IS '用途：login、bind、reauth；不同用途的码不能互用';
COMMENT ON COLUMN verification_codes.code_hmac IS '验证码的 HMAC-SHA256（密钥是 USER_OTP_HMAC_KEY），不存明文';
COMMENT ON COLUMN verification_codes.attempts IS '已提交的次数（含正确的那次），达到上限后这个码作废';
COMMENT ON COLUMN verification_codes.expires_at IS '过期时间；发新码时旧码的过期时间改为当时';
COMMENT ON COLUMN verification_codes.consumed_at IS '验证通过的时间；NULL 表示还没有验证通过';
COMMENT ON COLUMN verification_codes.created_at IS '发码时间，重发冷却按它计算';
COMMENT ON COLUMN verification_codes.updated_at IS '最后更新时间';

CREATE TABLE verification_counters (
    key TEXT,
    window_start TIMESTAMPTZ,
    count BIGINT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_verification_counters PRIMARY KEY (key, window_start),
    CONSTRAINT ck_verification_counters_count CHECK (count > 0)
);

-- 清理任务按过期时间删除。
CREATE INDEX idx_verification_counters_expires_at ON verification_counters (expires_at);

COMMENT ON TABLE verification_counters IS '发码的固定窗口计数（每个号码、每个 IP、全站短信预算），会产生短信费，多实例共享、严格计数';
COMMENT ON COLUMN verification_counters.key IS '计数项，由 user 模块按固定规则生成，号码只存摘要';
COMMENT ON COLUMN verification_counters.window_start IS '窗口起点（UTC 按窗口长度取整）';
COMMENT ON COLUMN verification_counters.count IS '窗口内已放行的次数';
COMMENT ON COLUMN verification_counters.expires_at IS '窗口结束时间，到期由定时任务删除';
COMMENT ON COLUMN verification_counters.created_at IS '窗口内第一次计数的时间';
COMMENT ON COLUMN verification_counters.updated_at IS '最后更新时间';
