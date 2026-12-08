package domain

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
	"uuid"

	"app.local/internal/kit/uow"
)

// Config 是 file 的业务参数；零值字段用 DefaultConfig 的值。
type Config struct {
	Quota Quota
	// UploadTTL 是表单直传凭证的有效期。
	UploadTTL time.Duration
	// CompleteWindow 是申请之后允许确认的时间。
	CompleteWindow time.Duration
	// MaxCompleteAttempts 是每个文件确认（检查与发布）的次数上限。
	MaxCompleteAttempts int
	// CopyTimeout 是一次确认里访问对象存储的截止时间，从登记之后算。
	CopyTimeout time.Duration
	// Protection 是最近一次确认登记之后不删对象的时间：要远大于 CopyTimeout，让超时前已经发出的复制有余量在对象存储
	// 端完成，清理才不会先删后建、留下孤儿。
	Protection time.Duration
	// DeletedRetention 是 deleted 行保留做审计的时间。
	DeletedRetention time.Duration
	// CounterRetentionDays 是上传计数行保留的天数。
	CounterRetentionDays int
	// CacheControl 写在公开的正式对象上：key 含 file_id，内容不可变，可以长缓存。
	CacheControl string
}

// DeleteBatchSize 是每个删除任务（file_delete、file_purge）至多处理的文件数；DeleteCallsPerFile 是每个文件的删除调用
// 次数（正式 key 和暂存 key）。两者和单次调用的超时一起决定删除任务的 Timeout，见 jobs 的测试。
const (
	DeleteBatchSize    = 20
	DeleteCallsPerFile = 2
)

func DefaultConfig() Config {
	return Config{
		UploadTTL:            10 * time.Minute,
		CompleteWindow:       time.Hour,
		MaxCompleteAttempts:  10,
		CopyTimeout:          time.Minute,
		Protection:           time.Hour,
		DeletedRetention:     30 * 24 * time.Hour,
		CounterRetentionDays: 7,
		CacheControl:         "public, max-age=86400",
	}
}

// Deps 是 Service 的依赖。Store 为 nil 表示没有配置对象存储服务商：上传接口返回 ErrStorageUnavailable，已有文件
// 解析为"不存在"，清理只处理数据库。
type Deps struct {
	Files     Repository
	Counters  CounterRepository
	Store     ObjectStore
	Owners    OwnerDirectory
	Publisher Publisher
	UoW       uow.UnitOfWork
	Purposes  *Purposes
	Config    Config
	Logger    *slog.Logger
	// Now 为 nil 时用 time.Now；只用于生成正式 key 的年月和凭证过期时间，状态判断一律用数据库时钟。
	Now func() time.Time
}

type Service struct {
	files     Repository
	counters  CounterRepository
	store     ObjectStore
	owners    OwnerDirectory
	publisher Publisher
	uow       uow.UnitOfWork
	purposes  *Purposes
	cfg       Config
	logger    *slog.Logger
	now       func() time.Time
}

func NewService(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Purposes == nil {
		d.Purposes = &Purposes{}
	}
	return &Service{
		files: d.Files, counters: d.Counters, store: d.Store, owners: d.Owners, publisher: d.Publisher, uow: d.UoW,
		purposes: d.Purposes, cfg: d.Config, logger: d.Logger, now: d.Now,
	}
}

// StorageConfigured 报告是否配置了对象存储服务商。
func (s *Service) StorageConfigured() bool { return s.store != nil }

// CreateUpload 是申请上传：校验用途与配额，同一事务建 pending 行和计数，事务外生成只能写暂存 key 的表单。
func (s *Service) CreateUpload(ctx context.Context, in UploadRequest) (*Upload, error) {
	p, ok := s.purposes.Get(in.Purpose)
	if !ok || p.Uploader != in.Owner.Kind {
		return nil, fmt.Errorf("create upload: %w", ErrPurposeInvalid)
	}
	ct := normalizeMIME(in.ContentType)
	ext, allowed := extensions[ct]
	if !allowed || !slices.Contains(p.MIME, ct) {
		return nil, fmt.Errorf("create upload: %w", ErrTypeNotAllowed)
	}
	if in.Size < 1 || in.Size > p.MaxBytes {
		return nil, fmt.Errorf("create upload: %w", ErrSizeInvalid)
	}
	if s.store == nil {
		return nil, fmt.Errorf("create upload: %w", ErrStorageUnavailable)
	}
	now := s.now().UTC()
	id := uuid.NewV7().String()
	f := &File{
		ID:           id,
		Purpose:      p.Name,
		Owner:        in.Owner,
		Visibility:   VisibilityPrivate,
		DeclaredMIME: ct,
		DeclaredSize: in.Size,
		ObjectKey:    fmt.Sprintf("%s/%04d/%02d/%s%s", p.Name, now.Year(), int(now.Month()), id, ext),
		OriginalName: sanitizeFilename(in.Filename),
		Status:       StatusPending,
	}
	if p.Public {
		f.Visibility = VisibilityPublic
	}
	err := s.uow.Run(ctx, func(ctx context.Context) error {
		if err := s.counters.Consume(ctx, in.Owner, in.Size, s.cfg.Quota); err != nil {
			return err
		}
		return s.files.Insert(ctx, f)
	})
	if err != nil {
		return nil, fmt.Errorf("create upload: %w", err)
	}
	expires := now.Add(s.cfg.UploadTTL)
	form, err := s.store.PresignPost(PostInput{Key: StagingKey(id), ContentType: ct, Size: in.Size, Expires: expires})
	if err != nil {
		return nil, fmt.Errorf("create upload: presign: %w", err)
	}
	return &Upload{File: f, URL: form.URL, Fields: form.Fields, ExpiresAt: expires}, nil
}

// Complete 是确认并发布。所有请求共用申请时确定的正式 key：先看正式对象是否已经存在（此前某次检查后的复制已完成，
// 只恢复数据库），否则检查暂存内容，再按源 ETag 复制到正式 key 并禁止覆盖。第一个检查通过的复制获胜，之后任何请求都
// 改变不了正式对象；写进数据库的 ETag、类型、大小都是正式对象自己的值。
func (s *Service) Complete(ctx context.Context, owner Owner, id string) (*File, error) {
	if s.store == nil {
		return nil, fmt.Errorf("complete upload: %w", ErrStorageUnavailable)
	}
	f, err := s.beginAttempt(ctx, owner, id)
	if err != nil {
		return nil, fmt.Errorf("complete upload: %w", err)
	}
	if f.Status == StatusReady {
		return f, nil
	}
	ctx, cancel := context.WithTimeout(ctx, s.cfg.CopyTimeout)
	defer cancel()
	v, err := s.publish(ctx, f)
	if err != nil {
		return nil, fmt.Errorf("complete upload: %w", err)
	}
	return v, nil
}

// beginAttempt 在行锁内检查归属、状态、时限和次数上限，并登记这次确认。上限与登记在同一把行锁里，并发绕不过去。
// 返回 ready 的文件时调用方直接返回它。
func (s *Service) beginAttempt(ctx context.Context, owner Owner, id string) (*File, error) {
	var out *File
	err := s.uow.Run(ctx, func(ctx context.Context) error {
		f, now, err := s.files.Lock(ctx, id)
		if err != nil {
			return err
		}
		if f.Owner != owner {
			return ErrNotFound
		}
		switch f.Status {
		case StatusReady:
			out = f
			return nil
		case StatusPending:
		default:
			return ErrNotFound
		}
		if now.Sub(f.CreatedAt) > s.cfg.CompleteWindow {
			return ErrUploadExpired
		}
		if f.CompleteAttempts >= s.cfg.MaxCompleteAttempts {
			return ErrAttemptsExceeded
		}
		if err := s.files.RecordAttempt(ctx, id); err != nil {
			return err
		}
		out = f
		return nil
	})
	return out, err
}

func (s *Service) publish(ctx context.Context, f *File) (*File, error) {
	dst := f.Bucket()
	// 正式对象只能由检查通过、锁定源 ETag 的复制创建，存在就说明此前某次确认已经发布，暂存内容可能已被覆盖，不再检查它。
	if info, err := s.store.Stat(ctx, dst, f.ObjectKey); err == nil {
		return s.markReady(ctx, f, info)
	} else if !errors.Is(err, ErrObjectNotFound) {
		return nil, err
	}

	staging := StagingKey(f.ID)
	src, err := s.store.Stat(ctx, BucketPrivate, staging)
	if errors.Is(err, ErrObjectNotFound) {
		return nil, ErrNotUploaded
	}
	if err != nil {
		return nil, err
	}
	if src.Size != f.DeclaredSize || normalizeMIME(src.ContentType) != f.DeclaredMIME {
		return s.reject(ctx, f)
	}
	head, err := s.store.ReadPrefix(ctx, BucketPrivate, staging, src.ETag, 512)
	if errors.Is(err, ErrPreconditionFailed) {
		return nil, ErrContentChanged
	}
	if err != nil {
		return nil, err
	}
	if normalizeMIME(http.DetectContentType(head)) != f.DeclaredMIME {
		return s.reject(ctx, f)
	}

	etag, err := s.store.Copy(ctx, CopyInput{
		SrcBucket: BucketPrivate, SrcKey: staging, SrcETag: src.ETag,
		DstBucket: dst, DstKey: f.ObjectKey, ContentType: f.DeclaredMIME, CacheControl: s.cacheControl(f),
	})
	switch {
	case err == nil:
		return s.markReady(ctx, f, ObjectInfo{ETag: etag, ContentType: f.DeclaredMIME, Size: src.Size})
	case errors.Is(err, ErrPreconditionFailed):
		return nil, ErrContentChanged
	case errors.Is(err, ErrObjectAlreadyExists):
		// 另一个检查通过的请求先发布了；本次检查的是另一份暂存内容，写库只能用正式对象自己的值。
		info, err := s.store.Stat(ctx, dst, f.ObjectKey)
		if err != nil {
			return nil, err
		}
		return s.markReady(ctx, f, info)
	default:
		return nil, err
	}
}

func (s *Service) cacheControl(f *File) string {
	if f.Visibility == VisibilityPublic {
		return s.cfg.CacheControl
	}
	return "private, max-age=0"
}

func (s *Service) markReady(ctx context.Context, f *File, info ObjectInfo) (*File, error) {
	ok, err := s.files.MarkReady(ctx, f.ID, info.ETag, normalizeMIME(info.ContentType), info.Size)
	if err != nil {
		return nil, err
	}
	return s.settled(ctx, f.ID, ok)
}

// reject 只有 pending → deleting 的条件更新成功才返回 ErrContentRejected；另一请求已经发布时返回已有的结果。
func (s *Service) reject(ctx context.Context, f *File) (*File, error) {
	ok, err := s.files.Reject(ctx, f.ID)
	if err != nil {
		return nil, err
	}
	if ok {
		return nil, ErrContentRejected
	}
	return s.settled(ctx, f.ID, false)
}

// settled 在条件更新之后重新读状态：ready 返回同一份结果，其余一律"不存在"。
func (s *Service) settled(ctx context.Context, id string, updated bool) (*File, error) {
	v, err := s.files.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if v.Status != StatusReady {
		if updated {
			return nil, fmt.Errorf("file %s: status %s right after ready", id, v.Status)
		}
		return nil, ErrNotFound
	}
	return v, nil
}

// Get 返回上传者自己的文件；不属于他的一律"不存在"。
func (s *Service) Get(ctx context.Context, owner Owner, id string) (*File, error) {
	f, err := s.files.Get(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get file: %w", err)
	}
	if f.Owner != owner || f.Status == StatusDeleted {
		return nil, fmt.Errorf("get file: %w", ErrNotFound)
	}
	return f, nil
}

// Usable 是业务模块写入 file_id 之前的校验（在业务事务之前调用）：归属一致、用途一致、已发布。
func (s *Service) Usable(ctx context.Context, id string, owner Owner, purpose string) error {
	f, err := s.files.Get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return ErrNotUsable
	}
	if err != nil {
		return fmt.Errorf("file usable: %w", err)
	}
	if f.Owner != owner || f.Purpose != purpose || f.Status != StatusReady {
		return ErrNotUsable
	}
	return nil
}

// PublicURLs 批量解析公开文件的地址；不存在、不是 ready、不是公开文件的不在结果里，没有配置服务商时结果为空。
func (s *Service) PublicURLs(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if s.store == nil || len(ids) == 0 {
		return out, nil
	}
	files, err := s.files.GetMany(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("file public urls: %w", err)
	}
	for id, f := range files {
		if f.Status == StatusReady && f.Visibility == VisibilityPublic {
			out[id] = s.store.PublicURL(f.ObjectKey)
		}
	}
	return out, nil
}

// PublicURL 是上传者自己刚发布的公开文件的地址，私有文件或没有服务商时为空串。
func (s *Service) PublicURL(f *File) string {
	if s.store == nil || f.Status != StatusReady || f.Visibility != VisibilityPublic {
		return ""
	}
	return s.store.PublicURL(f.ObjectKey)
}

// CheckStorage 检查对象存储满足发布的前提，启动时和每日各跑一次：
//   - 已配置 Bucket 的版本控制从未开启：开启或暂停会让禁止覆盖失效，删除也只留删除标记；publicBucket 为 false 时不查
//     公开 Bucket（没有登记公开用途）；
//   - 服务商真的执行"目标已存在就不复制"：在私有 Bucket 的暂存区写一个探测对象，再以它自己为目标做一次禁止覆盖的复制，
//     必须报已存在。有的 S3 兼容服务静默忽略这个条件（如 MinIO 社区版），协议层看不出来，只能实测。
func (s *Service) CheckStorage(ctx context.Context, publicBucket bool) error {
	if s.store == nil {
		return nil
	}
	buckets := []Bucket{BucketPrivate}
	if publicBucket {
		buckets = append(buckets, BucketPublic)
	}
	for _, b := range buckets {
		v, err := s.store.Versioning(ctx, b)
		if err != nil {
			return fmt.Errorf("file: query versioning of the %s bucket: %w", b, err)
		}
		if v != VersioningOff {
			return fmt.Errorf("file: versioning of the %s bucket is %s: a bucket that has ever had versioning cannot be used "+
				"(overwrite protection does not work and deletes only add delete markers); create a new bucket", b, v)
		}
	}
	return s.probeOverwriteProtection(ctx)
}

// probeOverwriteProtection 写两个探测对象，把一个复制到另一个上。不复制到自身：有的服务商把"复制到自身"当作改元数据，
// 不受禁止覆盖约束，而发布时的源和目标永远是两个 key。
func (s *Service) probeOverwriteProtection(ctx context.Context) error {
	prefix := StagingKey("probe-" + uuid.NewV7().String())
	src, dst := prefix+"-src", prefix+"-dst"
	defer func() {
		// 删除失败只多留暂存对象，由暂存区的生命周期规则清掉，不影响检查结论。
		for _, key := range []string{src, dst} {
			if err := s.store.Delete(context.WithoutCancel(ctx), BucketPrivate, key); err != nil {
				s.logger.WarnContext(ctx, "file: delete the overwrite protection probe", slog.String("key", key), slog.Any("error", err))
			}
		}
	}()
	for _, key := range []string{src, dst} {
		if err := s.store.Write(ctx, BucketPrivate, key, "text/plain", []byte(key)); err != nil {
			return fmt.Errorf("file: write the overwrite protection probe: %w", err)
		}
	}
	info, err := s.store.Stat(ctx, BucketPrivate, src)
	if err != nil {
		return fmt.Errorf("file: stat the overwrite protection probe: %w", err)
	}
	_, err = s.store.Copy(ctx, CopyInput{SrcBucket: BucketPrivate, SrcKey: src, SrcETag: info.ETag, DstBucket: BucketPrivate, DstKey: dst,
		ContentType: "text/plain", CacheControl: "no-store"})
	switch {
	case errors.Is(err, ErrObjectAlreadyExists):
		return nil
	case err == nil:
		return errors.New("file: the object storage overwrote an existing object although the copy forbids it: published files " +
			"would not be immutable; this provider is not supported")
	default:
		return fmt.Errorf("file: probe overwrite protection: %w", err)
	}
}

func normalizeMIME(s string) string {
	t, _, err := mime.ParseMediaType(s)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(s))
	}
	return t
}

// sanitizeFilename 去掉路径和控制字符，截到 200 个字符；只用于私有文件下载时的 Content-Disposition。
func sanitizeFilename(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > 200 {
		name = string([]rune(name)[:200])
	}
	return name
}
