// Package aliyunoss 是阿里云 OSS 的协议实现：V4 签名（OSS4-HMAC-SHA256）、PostObject 的 policy 表单、HeadObject、
// 带 If-Match 的 Range GetObject、带源 ETag 条件和禁止覆盖的 CopyObject、DeleteObject、GetBucketVersioning。
// 不认识文件、用途和业务；服务端发起的调用都经 httpclient。没有引入 OSS SDK：新版 SDK 不提供 PostObject 的 policy
// 签名，而这里用到的动作很少，签名由 signer_test.go 里摘自 SDK 的用例固定。
package aliyunoss

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"app.local/internal/platform/httpclient"
	"app.local/internal/platform/objectstore"
)

// ServiceError 是 OSS 返回的错误应答。Code 是 OSS 的错误码（如 AccessDenied），也是指标的 error_type。
type ServiceError struct {
	Status    int
	Code      string
	Message   string
	RequestID string
}

func (e *ServiceError) Error() string {
	return fmt.Sprintf("status %d %s: %s (request id %s)", e.Status, e.Code, e.Message, e.RequestID)
}

func (e *ServiceError) ErrorType() string { return e.Code }

// Config 是一个阿里云账号在一个地域的 OSS 配置。
type Config struct {
	AccessKeyID     string
	AccessKeySecret string
	// Region 是阿里云的 Region ID（如 cn-hangzhou，不带 oss- 前缀），V4 签名需要。
	Region string
	// Endpoint 是客户端访问的地址（表单直传），为空时是 oss-<Region>.aliyuncs.com；InternalEndpoint 是服务端调用的
	// 地址，为空时同 Endpoint（同地域 ECS 上可填 oss-<Region>-internal.aliyuncs.com 走内网）。都只写域名。
	Endpoint         string
	InternalEndpoint string
	// PlainHTTP 用 http 而不是 https，只给测试的假服务器用。
	PlainHTTP bool
	// Now 为 nil 时用 time.Now，测试用它固定签名。
	Now func() time.Time
	// Metrics 是出站调用的指标（进程里一份），为 nil 时不记。
	Metrics *httpclient.Metrics
	// Transport 为 nil 时用默认的；测试把所有 Bucket 的域名都接到假服务器上。
	Transport http.RoundTripper
}

// Validate 检查配置是否齐全。
func (c Config) Validate() error {
	if c.AccessKeyID == "" || c.AccessKeySecret == "" || c.Region == "" {
		return errors.New("aliyun oss: access key id, access key secret and region are required")
	}
	return nil
}

// Client 调用一个或几个 Bucket，可以并发使用；实现 objectstore.Client。
type Client struct {
	cfg     Config
	signer  signer
	buckets map[string]*httpclient.Client
}

// New 构造客户端；buckets 是要访问的 Bucket，每个一个 httpclient（OSS 用 Bucket 子域名访问）。
func New(cfg Config, buckets ...string) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.Endpoint == "" {
		cfg.Endpoint = "oss-" + cfg.Region + ".aliyuncs.com"
	}
	if cfg.InternalEndpoint == "" {
		cfg.InternalEndpoint = cfg.Endpoint
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	c := &Client{
		cfg:     cfg,
		signer:  signer{accessKeyID: cfg.AccessKeyID, accessKeySecret: cfg.AccessKeySecret, region: cfg.Region},
		buckets: map[string]*httpclient.Client{},
	}
	for _, b := range buckets {
		if b == "" {
			return nil, errors.New("aliyun oss: empty bucket name")
		}
		hc, err := httpclient.New(httpclient.Config{
			Service: "aliyun_oss", BaseURL: c.scheme() + "://" + b + "." + cfg.InternalEndpoint, Metrics: cfg.Metrics,
			Transport: cfg.Transport,
		})
		if err != nil {
			return nil, fmt.Errorf("aliyun oss: %w", err)
		}
		c.buckets[b] = hc
	}
	return c, nil
}

func (c *Client) scheme() string {
	if c.cfg.PlainHTTP {
		return "http"
	}
	return "https"
}

// PresignPost 返回表单直传的地址和字段（纯计算）。客户端把字段原样放进 multipart 表单，文件放在最后一个字段 file。
// policy 锁死 key、大小和 success_action_status；x-oss-content-type 和 x-oss-forbid-overwrite 只作为表单字段，
// 服务端不把它们当作正确性依据（类型以事后 HEAD 为准，不可变由服务端复制时的请求头保证）。
func (c *Client) PresignPost(p objectstore.PostPolicy) (string, map[string]string, error) {
	now := c.cfg.Now().UTC()
	credential := c.signer.credential(now)
	date := now.Format(dateTimeFormat)
	policy := map[string]any{
		"expiration": p.Expires.UTC().Format("2006-01-02T15:04:05.000Z"),
		"conditions": []any{
			map[string]string{"bucket": p.Bucket},
			map[string]string{"x-oss-signature-version": algorithm},
			map[string]string{"x-oss-credential": credential},
			map[string]string{"x-oss-date": date},
			[]any{"eq", "$key", p.Key},
			[]any{"content-length-range", p.Size, p.Size},
			[]any{"eq", "$success_action_status", "204"},
		},
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		return "", nil, fmt.Errorf("aliyun oss: encode policy: %w", err)
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	fields := map[string]string{
		"key":                     p.Key,
		"policy":                  encoded,
		"x-oss-signature-version": algorithm,
		"x-oss-credential":        credential,
		"x-oss-date":              date,
		"x-oss-signature":         c.signer.postSignature(now, encoded),
		"success_action_status":   "204",
		"x-oss-content-type":      p.ContentType,
		"x-oss-forbid-overwrite":  "true",
	}
	return c.scheme() + "://" + p.Bucket + "." + c.cfg.Endpoint, fields, nil
}

// Head 是 HeadObject，不存在返回 ErrNotFound。
func (c *Client) Head(ctx context.Context, bucket, key string) (objectstore.Object, error) {
	var out objectstore.Object
	err := c.do(ctx, bucket, http.MethodHead, "HeadObject", key, "", http.Header{}, nil, func(r *httpclient.Response) error {
		size, err := strconv.ParseInt(r.Header.Get("Content-Length"), 10, 64)
		if err != nil {
			return fmt.Errorf("bad Content-Length %q", r.Header.Get("Content-Length"))
		}
		out = objectstore.Object{ETag: r.Header.Get("ETag"), ContentType: r.Header.Get("Content-Type"), Size: size}
		return nil
	})
	return out, err
}

// GetRange 读对象的前 n 个字节，ETag 不等于 ifMatch 时返回 ErrPreconditionFailed。用标准的 Range 行为：对象比 n 短时
// 截断返回，不会退化成整个对象。
func (c *Client) GetRange(ctx context.Context, bucket, key, ifMatch string, n int) ([]byte, error) {
	h := http.Header{}
	h.Set("Range", "bytes=0-"+strconv.Itoa(n-1))
	h.Set("If-Match", ifMatch)
	h.Set("x-oss-range-behavior", "standard")
	var out []byte
	err := c.do(ctx, bucket, http.MethodGet, "GetObject", key, "", h, nil, func(r *httpclient.Response) error {
		out = r.Body
		if len(out) > n {
			out = out[:n]
		}
		return nil
	})
	return out, err
}

// Copy 是 CopyObject，返回目标对象的 ETag（原样保留引号）。
func (c *Client) Copy(ctx context.Context, in objectstore.CopyRequest) (string, error) {
	h := http.Header{}
	h.Set("x-oss-copy-source", "/"+in.SrcBucket+"/"+escapePath(in.SrcKey))
	h.Set("x-oss-copy-source-if-match", in.IfMatch)
	h.Set("x-oss-forbid-overwrite", "true")
	h.Set("x-oss-metadata-directive", "REPLACE")
	h.Set("Content-Type", in.ContentType)
	if in.CacheControl != "" {
		h.Set("Cache-Control", in.CacheControl)
	}
	var etag string
	err := c.do(ctx, in.DstBucket, http.MethodPut, "CopyObject", in.DstKey, "", h, nil, func(r *httpclient.Response) error {
		var v struct {
			ETag string `xml:"ETag"`
		}
		if err := xml.Unmarshal(r.Body, &v); err != nil || v.ETag == "" {
			return fmt.Errorf("decode CopyObjectResult: %w", err)
		}
		etag = v.ETag
		return nil
	})
	return etag, err
}

// Put 是 PutObject（覆盖已有对象），只给前提检查的探测用。
func (c *Client) Put(ctx context.Context, bucket, key, contentType string, data []byte) error {
	h := http.Header{}
	h.Set("Content-Type", contentType)
	return c.do(ctx, bucket, http.MethodPut, "PutObject", key, "", h, data, nil)
}

// Delete 是 DeleteObject；对象不存在时 OSS 同样返回 204。
func (c *Client) Delete(ctx context.Context, bucket, key string) error {
	return c.do(ctx, bucket, http.MethodDelete, "DeleteObject", key, "", http.Header{}, nil, nil)
}

// Versioning 是 GetBucketVersioning：从未开启过返回空串，否则是 Enabled 或 Suspended。
func (c *Client) Versioning(ctx context.Context, bucket string) (string, error) {
	var status string
	err := c.do(ctx, bucket, http.MethodGet, "GetBucketVersioning", "", "versioning", http.Header{}, nil, func(r *httpclient.Response) error {
		var v struct {
			Status string `xml:"Status"`
		}
		if err := xml.Unmarshal(r.Body, &v); err != nil {
			return fmt.Errorf("decode VersioningConfiguration: %w", err)
		}
		status = v.Status
		return nil
	})
	return status, err
}

// do 签名并发送一个请求。query 只支持一个不带值的子资源（如 versioning）：拼进 Path，保持 ?versioning 的原样形式。
func (c *Client) do(ctx context.Context, bucket, method, op, key, query string, h http.Header, body []byte, handle func(*httpclient.Response) error) error {
	hc, ok := c.buckets[bucket]
	if !ok {
		return fmt.Errorf("aliyun oss: bucket %q was not configured", bucket)
	}
	h.Set("Authorization", c.signer.authorization(method, bucket, key, query, h, nil, c.cfg.Now()))
	path, template := "/"+escapePath(key), "/{key}"
	if key == "" {
		path, template = "/", "/"
	}
	if query != "" {
		path += "?" + query
		template += "?" + query
	}
	return hc.Do(ctx, httpclient.Request{Method: method, Op: op, Template: template, Path: path, Header: h, Body: body}, func(r *httpclient.Response) error {
		if !r.OK() {
			return responseError(r)
		}
		if handle == nil {
			return nil
		}
		return handle(r)
	})
}

func responseError(r *httpclient.Response) error {
	e := &ServiceError{Status: r.Status, RequestID: r.Header.Get("x-oss-request-id")}
	body := r.Body
	// HEAD 没有应答体，错误 XML 以 Base64 放在 x-oss-err 头里。
	if len(body) == 0 {
		if v, err := base64.StdEncoding.DecodeString(r.Header.Get("x-oss-err")); err == nil {
			body = v
		}
	}
	var v struct {
		Code      string `xml:"Code"`
		Message   string `xml:"Message"`
		RequestID string `xml:"RequestId"`
	}
	if xml.Unmarshal(body, &v) == nil {
		e.Code, e.Message = v.Code, v.Message
		if v.RequestID != "" {
			e.RequestID = v.RequestID
		}
	}
	if e.Code == "" {
		e.Code = http.StatusText(r.Status)
	}
	switch {
	case r.Status == http.StatusNotFound && (e.Code == "NoSuchKey" || e.Code == http.StatusText(http.StatusNotFound)):
		return fmt.Errorf("%w: %w", objectstore.ErrNotFound, e)
	case r.Status == http.StatusPreconditionFailed:
		return fmt.Errorf("%w: %w", objectstore.ErrPreconditionFailed, e)
	case e.Code == "FileAlreadyExists":
		return fmt.Errorf("%w: %w", objectstore.ErrAlreadyExists, e)
	}
	return e
}

var _ objectstore.Client = (*Client)(nil)
