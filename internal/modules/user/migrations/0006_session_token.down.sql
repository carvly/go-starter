DELETE FROM user_sessions;

ALTER TABLE user_sessions
    DROP CONSTRAINT uk_user_sessions_token_hash,
    DROP COLUMN token_hash,
    ADD COLUMN refresh_family TEXT NOT NULL,
    ADD COLUMN refresh_token_hash TEXT NOT NULL,
    ADD COLUMN previous_refresh_token_hash TEXT,
    ADD COLUMN rotated_at TIMESTAMPTZ,
    ADD CONSTRAINT uk_user_sessions_refresh_family UNIQUE (refresh_family);
