SET lock_timeout = '5s';

-- 会话改为单一的不透明令牌，不再有 refresh token：旧行没有令牌摘要，全部删除（用户重新登录），token_hash 才能 NOT NULL。
DELETE FROM user_sessions;

ALTER TABLE user_sessions
    DROP CONSTRAINT uk_user_sessions_refresh_family,
    DROP COLUMN refresh_family,
    DROP COLUMN refresh_token_hash,
    DROP COLUMN previous_refresh_token_hash,
    DROP COLUMN rotated_at,
    ADD COLUMN token_hash TEXT NOT NULL,
    ADD CONSTRAINT uk_user_sessions_token_hash UNIQUE (token_hash);

COMMENT ON COLUMN user_sessions.token_hash IS '会话令牌的摘要，按它定位会话；库里不存明文';
COMMENT ON COLUMN user_sessions.last_used_at IS '最后使用时间，鉴权时更新，精度约 1 分钟';

RESET lock_timeout;
