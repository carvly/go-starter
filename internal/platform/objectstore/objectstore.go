// Package objectstore 是对象存储服务商的公共约定：各服务商的协议实现（aliyunoss、s3）都实现 Client，错误都翻译成
// 这里的哨兵错误，业务适配层只认这一套。只收录"表单直传 + 带 ETag 条件的读 + 服务端复制且禁止覆盖目标"这条路径
// 需要的动作；做不到其中任何一项的服务商不提供实现。
package objectstore

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrNotFound 是对象（或复制的源对象）不存在。
	ErrNotFound = errors.New("objectstore: object not found")
	// ErrPreconditionFailed 是读或复制时源对象的 ETag 与给定的不符。
	ErrPreconditionFailed = errors.New("objectstore: precondition failed")
	// ErrAlreadyExists 是复制的目标已存在、没有被覆盖。
	ErrAlreadyExists = errors.New("objectstore: object already exists")
)

// PostPolicy 是一次表单直传：只能写 Key，大小锁死为 Size，Expires 之后失效。ContentType 写进对象元数据；服务商不一定
// 校验它与内容一致，正确性以事后 HEAD 和内容检查为准。
type PostPolicy struct {
	Bucket      string
	Key         string
	ContentType string
	Size        int64
	Expires     time.Time
}

// Object 是 HEAD 的结果；ETag 原样保留引号。
type Object struct {
	ETag        string
	ContentType string
	Size        int64
}

// CopyRequest 是同一账号、同一地域内的服务端复制：源 ETag 必须等于 IfMatch，目标已存在时不覆盖；目标的元数据替换为
// ContentType、CacheControl。
type CopyRequest struct {
	SrcBucket    string
	SrcKey       string
	IfMatch      string
	DstBucket    string
	DstKey       string
	ContentType  string
	CacheControl string
}

// Client 是一个服务商账号下若干 Bucket 的协议客户端，可以并发使用。
type Client interface {
	// PresignPost 返回表单直传的地址和字段（纯计算）。客户端把字段原样放进 multipart 表单，文件放在最后一个字段 file；
	// 成功时服务商返回 204。
	PresignPost(p PostPolicy) (url string, fields map[string]string, err error)
	// Head 不存在返回 ErrNotFound。
	Head(ctx context.Context, bucket, key string) (Object, error)
	// GetRange 读前 n 个字节（对象更短时返回整个对象），ETag 不等于 ifMatch 返回 ErrPreconditionFailed。
	GetRange(ctx context.Context, bucket, key, ifMatch string, n int) ([]byte, error)
	// Copy 返回目标对象的 ETag。源不存在返回 ErrNotFound，源 ETag 不符返回 ErrPreconditionFailed，目标已存在返回
	// ErrAlreadyExists。
	Copy(ctx context.Context, in CopyRequest) (string, error)
	// Put 直接写一个小对象（覆盖已有的）。只用于前提检查的探测，业务内容一律走表单直传。
	Put(ctx context.Context, bucket, key, contentType string, data []byte) error
	// Delete 对不存在的对象也返回成功。
	Delete(ctx context.Context, bucket, key string) error
	// Versioning 返回 Bucket 的版本控制状态：从未开启过是空串，否则是 Enabled 或 Suspended。
	Versioning(ctx context.Context, bucket string) (string, error)
}
