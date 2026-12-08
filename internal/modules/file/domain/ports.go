package domain

import (
	"context"
	"time"
)

// Repository 是 files 表。状态迁移都是带条件的单条 SQL，竞态敏感的判断写在同一条语句里。
type Repository interface {
	Insert(ctx context.Context, f *File) error
	Get(ctx context.Context, id string) (*File, error)
	// GetMany 返回存在的文件，缺失的 ID 不在结果里。
	GetMany(ctx context.Context, ids []string) (map[string]*File, error)
	// Lock 锁住文件行并返回数据库的当前时间；只能在事务里调用。不存在返回 ErrNotFound。
	Lock(ctx context.Context, id string) (*File, time.Time, error)
	// RecordAttempt 在 Lock 之后把确认次数加一、写 last_attempt_at。
	RecordAttempt(ctx context.Context, id string) error
	// MarkReady 条件更新 pending → ready，写入正式对象自己的 ETag、类型、大小；条件不满足返回 false。
	MarkReady(ctx context.Context, id, etag, mime string, size int64) (bool, error)
	// Reject 条件更新 pending → deleting；条件不满足返回 false。
	Reject(ctx context.Context, id string) (bool, error)
	// ExpirePending 把申请超过 window、且最近 protection 内没有确认的 pending 置为 deleting，返回条数。
	ExpirePending(ctx context.Context, window, protection time.Duration, limit int) (int, error)
	// DeletableAfter 按主键游标取 deleting 且确认保护期已过的文件（id > afterID，升序，至多 limit 个）。行已是 deleting
	// 时不会再有确认登记，last_attempt_at 不再变化，所以这里先读后删是安全的。
	DeletableAfter(ctx context.Context, afterID string, protection time.Duration, limit int) ([]File, error)
	// MarkDeleted 条件更新 deleting → deleted。
	MarkDeleted(ctx context.Context, id string) error
	// MarkOwnerDeleting 用一条 UPDATE ... RETURNING 把该所有者至多 limit 个 pending/ready 文件置为 deleting；
	// InFlight 由同一条语句按 RETURNING 的 last_attempt_at 判断，不先查后写。
	MarkOwnerDeleting(ctx context.Context, owner Owner, protection time.Duration, limit int) ([]Marked, error)
	// OwnersAfter 按 owner_id 游标返回有未删除文件的所有者（升序，至多 limit 个）。
	OwnersAfter(ctx context.Context, kind OwnerKind, afterID string, limit int) ([]string, error)
	// PurgeDeleted 物理删除 deleted_at 早于 olderThan 之前的行。
	PurgeDeleted(ctx context.Context, olderThan time.Duration) (int64, error)
}

// Quota 是申请上传时的计数限额，0 表示不限。
type Quota struct {
	OwnerDailyUploads int64
	OwnerDailyBytes   int64
	DailyBytesBudget  int64
}

// CounterRepository 是 file_upload_counters：每个上传者、全站每 UTC 日的申请次数和字节数。
type CounterRepository interface {
	// Consume 计入一次申请：上传者的次数和字节、全站字节各一条带条件的 upsert，超限返回 ErrQuotaExceeded 或
	// ErrBudgetExhausted。必须在建 pending 行的同一个事务里调用，超限时整体回滚。
	Consume(ctx context.Context, owner Owner, size int64, q Quota) error
	// PurgeOlderThan 删除 days 天以前的计数行。
	PurgeOlderThan(ctx context.Context, days int) (int64, error)
}

// Bucket 按读权限划分：私有 Bucket 放暂存区和私有文件，公开 Bucket 只放已发布的公开文件。
type Bucket uint8

const (
	BucketPrivate Bucket = iota + 1
	BucketPublic
)

func (b Bucket) String() string {
	if b == BucketPublic {
		return "public"
	}
	return "private"
}

// PostInput 是表单直传的条件：只能写 Key（私有 Bucket 的暂存 key），大小锁死为 Size。
type PostInput struct {
	Key         string
	ContentType string
	Size        int64
	Expires     time.Time
}

// PostForm 是表单直传的地址和字段。
type PostForm struct {
	URL    string
	Fields map[string]string
}

// ObjectInfo 是 HEAD 的结果。
type ObjectInfo struct {
	ETag        string
	ContentType string
	Size        int64
}

// CopyInput 是服务端复制：锁定源 ETag，并禁止覆盖目标，同时替换目标的 Content-Type 和 Cache-Control。
type CopyInput struct {
	SrcBucket    Bucket
	SrcKey       string
	SrcETag      string
	DstBucket    Bucket
	DstKey       string
	ContentType  string
	CacheControl string
}

// VersioningStatus 是 Bucket 的版本控制状态；从未开启过是空串。
type VersioningStatus string

const (
	VersioningOff       VersioningStatus = ""
	VersioningEnabled   VersioningStatus = "Enabled"
	VersioningSuspended VersioningStatus = "Suspended"
)

// ObjectStore 是对象存储服务商。业务内容只有这一条路径：POST policy 直传、带 ETag 条件的读、服务端复制和目标禁止覆盖。
type ObjectStore interface {
	// PresignPost 返回表单直传的 URL 和字段；只能写私有 Bucket 的暂存 key。纯计算。
	PresignPost(in PostInput) (PostForm, error)
	// Write 直接写一个小对象（覆盖已有的），只用于前提检查的探测，业务内容一律走表单直传。
	Write(ctx context.Context, b Bucket, key, contentType string, data []byte) error
	// Stat 不存在返回 ErrObjectNotFound。
	Stat(ctx context.Context, b Bucket, key string) (ObjectInfo, error)
	// ReadPrefix 读前 n 个字节，ETag 不符返回 ErrPreconditionFailed。
	ReadPrefix(ctx context.Context, b Bucket, key, etag string, n int) ([]byte, error)
	// Copy 返回目标 ETag。源 ETag 不符返回 ErrPreconditionFailed，目标已存在返回 ErrObjectAlreadyExists。
	Copy(ctx context.Context, in CopyInput) (string, error)
	// Delete 对不存在的对象也返回成功。
	Delete(ctx context.Context, b Bucket, key string) error
	// PublicURL 是公开域名 + key，纯拼接。
	PublicURL(key string) string
	// Versioning 返回 Bucket 的版本控制状态。
	Versioning(ctx context.Context, b Bucket) (VersioningStatus, error)
}

// OwnerDirectory 由组合根用 user 的公开资料查询实现：返回给定用户里仍然存在且没有注销的那些。只读。
type OwnerDirectory interface {
	LiveUsers(ctx context.Context, ids []string) (map[string]bool, error)
}

// Publisher 入队 file 自己的任务；必须在 UnitOfWork.Run 里调用。
type Publisher interface {
	EnqueuePurge(ctx context.Context, owner Owner) error
	EnqueueDelete(ctx context.Context, afterID string) error
}
