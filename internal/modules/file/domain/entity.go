// Package domain 是 file 模块的业务规则：把客户端直传的文件检查后发布成不可变的正式对象，供业务模块按 file_id 引用。
// file 不知道谁在用一个文件：业务模块上传完成后在自己的表里写 file_id，file 不保存引用关系，也不按引用回收。
package domain

import "time"

// Status 是文件的状态：pending → ready → deleting → deleted；pending 也可以直接进 deleting（过期、被拒、所有者注销）。
type Status string

const (
	StatusPending  Status = "pending"
	StatusReady    Status = "ready"
	StatusDeleting Status = "deleting"
	StatusDeleted  Status = "deleted"
)

// OwnerKind 是上传者的类型。
type OwnerKind string

const (
	OwnerUser OwnerKind = "user"
	// OwnerStaff 是后台员工。员工上传的是业务内容，不随员工账号删除；能否上传由后台接口的权限码 file:upload 决定。
	OwnerStaff OwnerKind = "staff"
)

// Owner 是上传者，也是业务使用文件时校验的归属。
type Owner struct {
	Kind OwnerKind
	ID   string
}

// Visibility 决定正式对象放在哪个 Bucket：public 放公开 Bucket、经公开域名访问；private 放私有 Bucket。
type Visibility string

const (
	VisibilityPublic  Visibility = "public"
	VisibilityPrivate Visibility = "private"
)

// File 是一次上传。ObjectKey 是申请时确定的固定正式 key；ETag、MIME、Size 是正式对象自己的值，只在 ready 之后有。
type File struct {
	ID               string
	Purpose          string
	Owner            Owner
	Visibility       Visibility
	DeclaredMIME     string
	DeclaredSize     int64
	ObjectKey        string
	ETag             string
	MIME             string
	Size             int64
	OriginalName     string
	Status           Status
	CompleteAttempts int
	// LastAttemptAt 是最近一次确认登记的时间，没有确认过时为 nil。
	LastAttemptAt *time.Time
	CreatedAt     time.Time
	ReadyAt       *time.Time
	DeletingAt    *time.Time
	DeletedAt     *time.Time
	UpdatedAt     time.Time
}

// Bucket 返回正式对象所在的 Bucket。
func (f *File) Bucket() Bucket {
	if f.Visibility == VisibilityPublic {
		return BucketPublic
	}
	return BucketPrivate
}

// StagingKey 是客户端直传的暂存 key，只在私有 Bucket。
func StagingKey(fileID string) string { return "staging/" + fileID }

// Upload 是申请上传的结果：客户端把 Fields 原样放进 multipart 表单，文件放在最后一个字段 file，POST 到 URL。
type Upload struct {
	File      *File
	URL       string
	Fields    map[string]string
	ExpiresAt time.Time
}

// UploadRequest 是申请上传的输入。
type UploadRequest struct {
	Owner       Owner
	Purpose     string
	ContentType string
	Size        int64
	Filename    string
}

// Marked 是注销清理时本批置为 deleting 的文件；InFlight 表示确认保护期还没过，对象暂不删除。
type Marked struct {
	File     File
	InFlight bool
}
