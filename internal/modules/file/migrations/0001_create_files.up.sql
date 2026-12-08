CREATE TABLE files (
    id UUID,
    purpose TEXT NOT NULL,
    owner_kind TEXT NOT NULL,
    owner_id TEXT NOT NULL,
    visibility TEXT NOT NULL,
    declared_mime TEXT NOT NULL,
    declared_size BIGINT NOT NULL,
    object_key TEXT NOT NULL,
    etag TEXT NOT NULL DEFAULT '',
    mime TEXT NOT NULL DEFAULT '',
    size BIGINT NOT NULL DEFAULT 0,
    original_name TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    complete_attempts BIGINT NOT NULL DEFAULT 0,
    last_attempt_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    ready_at TIMESTAMPTZ,
    deleting_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_files PRIMARY KEY (id),
    CONSTRAINT uk_files_object_key UNIQUE (object_key),
    CONSTRAINT ck_files_declared_size CHECK (declared_size > 0),
    CONSTRAINT ck_files_original_name CHECK (char_length(original_name) <= 200)
);

-- 注销清理与每日清扫：WHERE owner_kind = $1 AND owner_id = $2 AND status IN ('pending', 'ready')，
-- 以及 SELECT DISTINCT owner_id ... WHERE owner_kind = $1 AND owner_id > $2 AND status <> 'deleted' ORDER BY owner_id。
CREATE INDEX idx_files_owner_kind_owner_id ON files (owner_kind, owner_id) WHERE status <> 'deleted';
-- 每小时清理过期的申请：WHERE status = 'pending' AND created_at < now() - $1。
CREATE INDEX idx_files_pending_created_at ON files (created_at) WHERE status = 'pending';
-- 删除对象的续批链：WHERE status = 'deleting' AND id > $1 ORDER BY id LIMIT $2。
CREATE INDEX idx_files_deleting_id ON files (id) WHERE status = 'deleting';
-- 物理删除超过保留期的行：WHERE status = 'deleted' AND deleted_at < now() - $1。
CREATE INDEX idx_files_deleted_deleted_at ON files (deleted_at) WHERE status = 'deleted';

COMMENT ON TABLE files IS '文件：客户端直传、服务端检查后发布的对象；业务模块只持有 file_id，file 不保存引用关系';
COMMENT ON COLUMN files.id IS '文件 ID（对外的 file_id），应用层生成的 UUIDv7';
COMMENT ON COLUMN files.purpose IS '用途名，由使用它的业务模块声明，以模块名开头（如 user_avatar）；也是正式 key 的前缀';
COMMENT ON COLUMN files.owner_kind IS '上传者类型；取值 user 前台用户';
COMMENT ON COLUMN files.owner_id IS '上传者 ID，也是业务使用时校验的归属';
COMMENT ON COLUMN files.visibility IS '可见性，来自用途、建行时固定；取值 public 公开 Bucket、private 私有 Bucket';
COMMENT ON COLUMN files.declared_mime IS '申请时声明的 MIME 类型，确认时实际类型必须与它一致';
COMMENT ON COLUMN files.declared_size IS '申请时声明的字节数，表单直传的大小锁死为它';
COMMENT ON COLUMN files.object_key IS '固定正式 key（<purpose>/<yyyy>/<mm>/<id><ext>），申请时生成，ready 后不可变';
COMMENT ON COLUMN files.etag IS '正式对象自己的 ETag（含引号，服务商原样返回），ready 之前为空串';
COMMENT ON COLUMN files.mime IS '正式对象的 MIME 类型，ready 之前为空串';
COMMENT ON COLUMN files.size IS '正式对象的字节数，ready 之前为 0';
COMMENT ON COLUMN files.original_name IS '原始文件名（去掉路径和控制字符、截断），只用于私有文件下载时的 Content-Disposition；没有时为空串';
COMMENT ON COLUMN files.status IS '状态；取值 pending 已申请、ready 已发布、deleting 待删除对象、deleted 对象已删除';
COMMENT ON COLUMN files.complete_attempts IS '确认（检查与发布）的次数，有上限';
COMMENT ON COLUMN files.last_attempt_at IS '最近一次确认登记的时间，清理据此避开在途的复制；NULL 表示没有确认过';
COMMENT ON COLUMN files.created_at IS '申请时间';
COMMENT ON COLUMN files.ready_at IS '发布时间；NULL 表示还没有发布';
COMMENT ON COLUMN files.deleting_at IS '进入 deleting 的时间；NULL 表示还没有';
COMMENT ON COLUMN files.deleted_at IS '对象删除完成的时间，保留期后物理删除这一行；NULL 表示还没有';
COMMENT ON COLUMN files.updated_at IS '最后更新时间';

CREATE TABLE file_upload_counters (
    key TEXT,
    day DATE,
    uploads BIGINT NOT NULL,
    bytes BIGINT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_file_upload_counters PRIMARY KEY (key, day)
);

-- 清理任务按日期删除：WHERE day < $1。
CREATE INDEX idx_file_upload_counters_day ON file_upload_counters (day);

COMMENT ON TABLE file_upload_counters IS '上传申请的每日计数（每个上传者、全站字节预算），和建 pending 行同一事务、严格计数';
COMMENT ON COLUMN file_upload_counters.key IS '计数项：<owner_kind>:<owner_id> 是上传者，* 是全站';
COMMENT ON COLUMN file_upload_counters.day IS 'UTC 日期';
COMMENT ON COLUMN file_upload_counters.uploads IS '当日申请次数';
COMMENT ON COLUMN file_upload_counters.bytes IS '当日申请的字节数';
COMMENT ON COLUMN file_upload_counters.created_at IS '当日第一次计数的时间';
COMMENT ON COLUMN file_upload_counters.updated_at IS '最后更新时间';
