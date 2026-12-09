package file

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"app.local/internal/modules/file/domain"
	"app.local/internal/platform/httpclient"
	"app.local/internal/platform/objectstore"
	"app.local/internal/platform/objectstore/aliyunoss"
	"app.local/internal/platform/objectstore/s3"
)

// store 把服务商的协议客户端适配成 domain.ObjectStore：Bucket 按读权限换成配置的名字，服务商的错误翻译成 domain 的。
type store struct {
	c             objectstore.Client
	private       string
	public        string
	publicBaseURL string
}

// newClient 按配置的服务商构造协议客户端。LoadConfig 已保证配置齐全，构造失败说明配置校验漏了，panic。
func newClient(cfg Config, metrics *httpclient.Metrics) objectstore.Client {
	_, private, public := cfg.storage()
	buckets := []string{private}
	if public != "" {
		buckets = append(buckets, public)
	}
	var (
		c   objectstore.Client
		err error
	)
	switch {
	case cfg.AliyunOSS.any():
		o := cfg.AliyunOSS
		c, err = aliyunoss.New(aliyunoss.Config{AccessKeyID: o.AccessKeyID, AccessKeySecret: o.AccessKeySecret, Region: o.Region,
			Endpoint: o.Endpoint, InternalEndpoint: o.InternalEndpoint, Metrics: metrics}, buckets...)
	case cfg.S3.any():
		sc := cfg.s3Config()
		sc.Metrics = metrics
		c, err = s3.New(sc, buckets...)
	default:
		err = errors.New("no provider is configured")
	}
	if err != nil {
		panic("file: object storage config passed LoadConfig but does not build a client: " + err.Error())
	}
	return c
}

// postOrigin 是表单直传地址的 origin：PresignPost 是纯计算，直接用它算出地址，与签发给客户端的一致。
func postOrigin(c objectstore.Client, cfg Config) string {
	_, private, _ := cfg.storage()
	u, _, err := c.PresignPost(objectstore.PostPolicy{Bucket: private, Key: domain.StagingKey("origin"), ContentType: "image/png", Size: 1,
		Expires: time.Now().Add(time.Minute)})
	if err != nil {
		panic("file: object storage config passed LoadConfig but cannot presign an upload: " + err.Error())
	}
	return origin(u)
}

// origin 是地址的 scheme://host[:port]，解析不了或为空时返回空串。
func origin(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func newStore(c objectstore.Client, cfg Config) *store {
	_, private, public := cfg.storage()
	return &store{c: c, private: private, public: public, publicBaseURL: strings.TrimSuffix(cfg.PublicBaseURL, "/")}
}

func (s *store) bucket(b domain.Bucket) (string, error) {
	if b == domain.BucketPublic {
		if s.public == "" {
			return "", errors.New("file: public bucket is not configured")
		}
		return s.public, nil
	}
	return s.private, nil
}

func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, objectstore.ErrNotFound):
		return fmt.Errorf("%w: %w", domain.ErrObjectNotFound, err)
	case errors.Is(err, objectstore.ErrPreconditionFailed):
		return fmt.Errorf("%w: %w", domain.ErrPreconditionFailed, err)
	case errors.Is(err, objectstore.ErrAlreadyExists):
		return fmt.Errorf("%w: %w", domain.ErrObjectAlreadyExists, err)
	}
	return err
}

func (s *store) PresignPost(in domain.PostInput) (domain.PostForm, error) {
	u, fields, err := s.c.PresignPost(objectstore.PostPolicy{Bucket: s.private, Key: in.Key, ContentType: in.ContentType, Size: in.Size, Expires: in.Expires})
	if err != nil {
		return domain.PostForm{}, err
	}
	return domain.PostForm{URL: u, Fields: fields}, nil
}

func (s *store) Stat(ctx context.Context, b domain.Bucket, key string) (domain.ObjectInfo, error) {
	name, err := s.bucket(b)
	if err != nil {
		return domain.ObjectInfo{}, err
	}
	o, err := s.c.Head(ctx, name, key)
	if err != nil {
		return domain.ObjectInfo{}, mapErr(err)
	}
	return domain.ObjectInfo{ETag: o.ETag, ContentType: o.ContentType, Size: o.Size}, nil
}

func (s *store) ReadPrefix(ctx context.Context, b domain.Bucket, key, etag string, n int) ([]byte, error) {
	name, err := s.bucket(b)
	if err != nil {
		return nil, err
	}
	data, err := s.c.GetRange(ctx, name, key, etag, n)
	return data, mapErr(err)
}

func (s *store) Copy(ctx context.Context, in domain.CopyInput) (string, error) {
	src, err := s.bucket(in.SrcBucket)
	if err != nil {
		return "", err
	}
	dst, err := s.bucket(in.DstBucket)
	if err != nil {
		return "", err
	}
	etag, err := s.c.Copy(ctx, objectstore.CopyRequest{SrcBucket: src, SrcKey: in.SrcKey, IfMatch: in.SrcETag, DstBucket: dst,
		DstKey: in.DstKey, ContentType: in.ContentType, CacheControl: in.CacheControl})
	return etag, mapErr(err)
}

func (s *store) Write(ctx context.Context, b domain.Bucket, key, contentType string, data []byte) error {
	name, err := s.bucket(b)
	if err != nil {
		return err
	}
	return mapErr(s.c.Put(ctx, name, key, contentType, data))
}

func (s *store) Delete(ctx context.Context, b domain.Bucket, key string) error {
	name, err := s.bucket(b)
	if err != nil {
		return err
	}
	return mapErr(s.c.Delete(ctx, name, key))
}

func (s *store) PublicURL(key string) string { return s.publicBaseURL + "/" + key }

func (s *store) Versioning(ctx context.Context, b domain.Bucket) (domain.VersioningStatus, error) {
	name, err := s.bucket(b)
	if err != nil {
		return "", err
	}
	v, err := s.c.Versioning(ctx, name)
	return domain.VersioningStatus(v), err
}

var _ domain.ObjectStore = (*store)(nil)
