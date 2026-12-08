package domaintest

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"strings"
	"sync"

	"app.local/internal/modules/file/domain"
)

// Object 是内存对象存储里的一个对象。
type Object struct {
	Data         []byte
	ContentType  string
	CacheControl string
	ETag         string
}

// Store 是 domain.ObjectStore 的内存实现：ETag 是内容的 MD5（带引号，同服务商），实现源 ETag 条件、禁止覆盖和版本控制
// 状态。Before 钩子在每次调用之前执行，用来在两次请求之间插入"换掉暂存对象"之类的交错。
type Store struct {
	mu         sync.Mutex
	objects    map[domain.Bucket]map[string]Object
	versioning map[domain.Bucket]domain.VersioningStatus
	// Before 在每次调用（op 是方法名）之前、不持锁执行；返回错误时该调用直接返回这个错误。
	Before func(op string, b domain.Bucket, key string) error
	// IgnoreOverwriteProtection 模拟静默忽略"目标已存在就不复制"的服务商。
	IgnoreOverwriteProtection bool
	calls                     map[string]int
}

func NewStore() *Store {
	return &Store{
		objects:    map[domain.Bucket]map[string]Object{domain.BucketPrivate: {}, domain.BucketPublic: {}},
		versioning: map[domain.Bucket]domain.VersioningStatus{},
		calls:      map[string]int{},
	}
}

// ETagOf 是 data 在这个存储里的 ETag。
func ETagOf(data []byte) string {
	sum := md5.Sum(data)
	return `"` + strings.ToUpper(hex.EncodeToString(sum[:])) + `"`
}

// CopiedETag 是复制出的目标对象的 ETag。
func CopiedETag(data []byte) string { return ETagOf(append([]byte("copy:"), data...)) }

// Put 模拟客户端表单直传（覆盖已有对象）。
func (s *Store) Put(b domain.Bucket, key, contentType string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[b][key] = Object{Data: append([]byte(nil), data...), ContentType: contentType, ETag: ETagOf(data)}
}

// Keys 返回 Bucket 里的全部 key（无序）。
func (s *Store) Keys(b domain.Bucket) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.objects[b]))
	for k := range s.objects[b] {
		keys = append(keys, k)
	}
	return keys
}

// Object 返回对象，不存在时 ok 为 false。
func (s *Store) Object(b domain.Bucket, key string) (Object, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.objects[b][key]
	return o, ok
}

// Calls 返回某个方法被调用的次数。
func (s *Store) Calls(op string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[op]
}

// SetVersioning 设置 Bucket 的版本控制状态。
func (s *Store) SetVersioning(b domain.Bucket, v domain.VersioningStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.versioning[b] = v
}

func (s *Store) before(op string, b domain.Bucket, key string) error {
	s.mu.Lock()
	s.calls[op]++
	hook := s.Before
	s.mu.Unlock()
	if hook != nil {
		return hook(op, b, key)
	}
	return nil
}

func (s *Store) PresignPost(in domain.PostInput) (domain.PostForm, error) {
	return domain.PostForm{URL: "https://private.oss.test", Fields: map[string]string{"key": in.Key, "x-oss-content-type": in.ContentType}}, nil
}

func (s *Store) Stat(_ context.Context, b domain.Bucket, key string) (domain.ObjectInfo, error) {
	if err := s.before("Stat", b, key); err != nil {
		return domain.ObjectInfo{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.objects[b][key]
	if !ok {
		return domain.ObjectInfo{}, domain.ErrObjectNotFound
	}
	return domain.ObjectInfo{ETag: o.ETag, ContentType: o.ContentType, Size: int64(len(o.Data))}, nil
}

func (s *Store) ReadPrefix(_ context.Context, b domain.Bucket, key, etag string, n int) ([]byte, error) {
	if err := s.before("ReadPrefix", b, key); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.objects[b][key]
	if !ok {
		return nil, domain.ErrObjectNotFound
	}
	if o.ETag != etag {
		return nil, domain.ErrPreconditionFailed
	}
	return append([]byte(nil), o.Data[:min(n, len(o.Data))]...), nil
}

func (s *Store) Write(_ context.Context, b domain.Bucket, key, contentType string, data []byte) error {
	if err := s.before("Write", b, key); err != nil {
		return err
	}
	s.Put(b, key, contentType, data)
	return nil
}

func (s *Store) Copy(_ context.Context, in domain.CopyInput) (string, error) {
	if err := s.before("Copy", in.DstBucket, in.DstKey); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	src, ok := s.objects[in.SrcBucket][in.SrcKey]
	if !ok {
		return "", domain.ErrObjectNotFound
	}
	if src.ETag != in.SrcETag {
		return "", domain.ErrPreconditionFailed
	}
	if _, exists := s.objects[in.DstBucket][in.DstKey]; exists && s.versioning[in.DstBucket] == domain.VersioningOff && !s.IgnoreOverwriteProtection {
		return "", domain.ErrObjectAlreadyExists
	}
	// 目标 ETag 故意与源不同：服务商不保证两者相等，写库必须用目标自己的值。
	etag := CopiedETag(src.Data)
	s.objects[in.DstBucket][in.DstKey] = Object{Data: src.Data, ContentType: in.ContentType, CacheControl: in.CacheControl, ETag: etag}
	return etag, nil
}

func (s *Store) Delete(_ context.Context, b domain.Bucket, key string) error {
	if err := s.before("Delete", b, key); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects[b], key)
	return nil
}

func (s *Store) PublicURL(key string) string { return "https://files.test/" + key }

func (s *Store) Versioning(_ context.Context, b domain.Bucket) (domain.VersioningStatus, error) {
	if err := s.before("Versioning", b, ""); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.versioning[b], nil
}

var _ domain.ObjectStore = (*Store)(nil)

// ErrInjected 是测试注入的对象存储故障。
var ErrInjected = errors.New("domaintest: injected object store failure")

// Publisher 记录入队的任务。
type Publisher struct {
	mu      sync.Mutex
	Purges  []domain.Owner
	Deletes []string
}

func (p *Publisher) EnqueuePurge(_ context.Context, owner domain.Owner) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Purges = append(p.Purges, owner)
	return nil
}

func (p *Publisher) EnqueueDelete(_ context.Context, afterID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Deletes = append(p.Deletes, afterID)
	return nil
}

// Owners 是 domain.OwnerDirectory 的 fake：只有 Live 里的用户存在且没有注销。
type Owners struct {
	Live map[string]bool
}

func (o Owners) LiveUsers(_ context.Context, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, id := range ids {
		if o.Live[id] {
			out[id] = true
		}
	}
	return out, nil
}
