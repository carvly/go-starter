SET lock_timeout = '5s';

ALTER TABLE users ADD COLUMN avatar_file_id UUID;

COMMENT ON COLUMN users.avatar_file_id IS '用户上传的头像（file 模块的 file_id），有值时优先于 avatar_url；NULL 表示没有上传头像';

RESET lock_timeout;
