// Package s3 是 S3 兼容服务商的协议实现：SigV4 签名、POST Object 的 policy 表单、HeadObject、带 If-Match 的 Range
// GetObject、带源 ETag 条件和目标 If-None-Match: * 的 CopyObject、DeleteObject、GetBucketVersioning。不认识文件、用途
// 和业务；服务端发起的调用都经 httpclient。没有引入 AWS SDK：用到的动作很少，签名由 signer_test.go 里摘自 AWS 文档的用例
// 固定，协议行为由真实服务（MinIO 容器、osslive 式的 s3live 测试）验证。
//
// 只支持同时具备 objectstore 包所列全部能力的服务商，逐家核对的结论见 internal/modules/file/docs/file.md 的"服务商"。
package s3

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"app.local/internal/platform/httpclient"
	"app.local/internal/platform/objectstore"
)

// ServiceError 是服务商返回的错误应答。Code 是 S3 的错误码（如 AccessDenied），也是指标的 error_type。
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

// Config 是一个账号在一个地域的 S3 兼容服务配置。
type Config struct {
	AccessKeyID     string
	SecretAccessKey string
	// Region 是签名用的区域（AWS 如 us-east-1；MinIO 默认 us-east-1）。
	Region string
	// Endpoint 是浏览器表单直传访问的地址，带 scheme、不带路径，为空时是 https://s3.<Region>.amazonaws.com；
	// InternalEndpoint 是服务端调用的地址，为空时同 Endpoint。
	Endpoint         string
	InternalEndpoint string
	// PathStyle 用 <endpoint>/<bucket>/<key> 寻址（MinIO 等自建服务），否则用 <bucket>.<endpoint 的主机>/<key>。
	PathStyle bool
	// Now 为 nil 时用 time.Now，测试用它固定签名。
	Now func() time.Time
	// Metrics 是出站调用的指标（进程里一份），为 nil 时不记。
	Metrics *httpclient.Metrics
	// Transport 为 nil 时用默认的。
	Transport http.RoundTripper
}

// Validate 检查配置是否齐全、地址是否规范。
func (c Config) Validate() error {
	if c.AccessKeyID == "" || c.SecretAccessKey == "" || c.Region == "" {
		return errors.New("s3: access key id, secret access key and region are required")
	}
	for _, e := range []string{c.Endpoint, c.InternalEndpoint} {
		if e == "" {
			continue
		}
		if _, err := parseEndpoint(e); err != nil {
			return err
		}
	}
	return nil
}

func parseEndpoint(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") ||
		u.RawQuery != "" || u.User != nil {
		return nil, fmt.Errorf("s3: endpoint must be scheme://host[:port], got %q", s)
	}
	u.Path = ""
	return u, nil
}

// Client 调用一个或几个 Bucket，可以并发使用；实现 objectstore.Client。
type Client struct {
	cfg     Config
	signer  signer
	public  *url.URL
	buckets map[string]*bucket
}

type bucket struct {
	hc   *httpclient.Client
	host string
	// prefix 是路径风格时的 /<bucket>，虚拟主机风格时为空。
	prefix string
}

// New 构造客户端；buckets 是要访问的 Bucket，每个一个 httpclient。
func New(cfg Config, buckets ...string) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.Endpoint == "" {
		cfg.Endpoint = "https://s3." + cfg.Region + ".amazonaws.com"
	}
	if cfg.InternalEndpoint == "" {
		cfg.InternalEndpoint = cfg.Endpoint
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	public, err := parseEndpoint(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	internal, err := parseEndpoint(cfg.InternalEndpoint)
	if err != nil {
		return nil, err
	}
	c := &Client{
		cfg:     cfg,
		signer:  signer{accessKeyID: cfg.AccessKeyID, secretAccessKey: cfg.SecretAccessKey, region: cfg.Region},
		public:  public,
		buckets: map[string]*bucket{},
	}
	for _, name := range buckets {
		if name == "" {
			return nil, errors.New("s3: empty bucket name")
		}
		base := c.bucketURL(internal, name)
		hc, err := httpclient.New(httpclient.Config{Service: "s3", BaseURL: base.Scheme + "://" + base.Host, Metrics: cfg.Metrics, Transport: cfg.Transport})
		if err != nil {
			return nil, fmt.Errorf("s3: %w", err)
		}
		c.buckets[name] = &bucket{hc: hc, host: base.Host, prefix: base.Path}
	}
	return c, nil
}

// bucketURL 是 Bucket 的根地址：虚拟主机风格是 scheme://<bucket>.<host>，路径风格是 scheme://<host>/<bucket>。
func (c *Client) bucketURL(endpoint *url.URL, name string) url.URL {
	u := *endpoint
	if c.cfg.PathStyle {
		u.Path = "/" + name
	} else {
		u.Host = name + "." + u.Host
	}
	return u
}

// PresignPost 返回表单直传的地址和字段（纯计算）。policy 锁死 key、大小、Content-Type 和 success_action_status。
// S3 的表单上传没有"禁止覆盖"，同一个暂存 key 在有效期内可以被重传；不可变由服务端复制时的源 ETag 条件和目标
// If-None-Match 保证。
func (c *Client) PresignPost(p objectstore.PostPolicy) (string, map[string]string, error) {
	now := c.cfg.Now().UTC()
	credential := c.signer.credential(now)
	date := now.Format(dateTimeFormat)
	policy := map[string]any{
		"expiration": p.Expires.UTC().Format("2006-01-02T15:04:05.000Z"),
		"conditions": []any{
			map[string]string{"bucket": p.Bucket},
			[]any{"eq", "$key", p.Key},
			[]any{"content-length-range", p.Size, p.Size},
			[]any{"eq", "$Content-Type", p.ContentType},
			[]any{"eq", "$success_action_status", "204"},
			map[string]string{"x-amz-algorithm": algorithm},
			map[string]string{"x-amz-credential": credential},
			map[string]string{"x-amz-date": date},
		},
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		return "", nil, fmt.Errorf("s3: encode policy: %w", err)
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	fields := map[string]string{
		"key":                   p.Key,
		"Content-Type":          p.ContentType,
		"success_action_status": "204",
		"policy":                encoded,
		"x-amz-algorithm":       algorithm,
		"x-amz-credential":      credential,
		"x-amz-date":            date,
		"x-amz-signature":       c.signer.postSignature(now, encoded),
	}
	u := c.bucketURL(c.public, p.Bucket)
	return u.String() + "/", fields, nil
}

// Head 是 HeadObject，不存在返回 objectstore.ErrNotFound。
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

// GetRange 读对象的前 n 个字节，ETag 不等于 ifMatch 时返回 objectstore.ErrPreconditionFailed。
func (c *Client) GetRange(ctx context.Context, bucket, key, ifMatch string, n int) ([]byte, error) {
	h := http.Header{}
	h.Set("Range", "bytes=0-"+strconv.Itoa(n-1))
	h.Set("If-Match", ifMatch)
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

// Copy 是 CopyObject，返回目标对象的 ETag（原样保留引号）。源 ETag 条件和目标 If-None-Match: * 不满足时 S3 都返回
// 412，这里再 HEAD 一次目标来区分：目标存在返回 objectstore.ErrAlreadyExists，否则返回 ErrPreconditionFailed。
// 两次请求之间目标被另一个复制创建时同样报"已存在"，与先到达的那次复制的结果一致。
func (c *Client) Copy(ctx context.Context, in objectstore.CopyRequest) (string, error) {
	h := http.Header{}
	h.Set("x-amz-copy-source", "/"+in.SrcBucket+"/"+escapePath(in.SrcKey))
	h.Set("x-amz-copy-source-if-match", in.IfMatch)
	h.Set("If-None-Match", "*")
	h.Set("x-amz-metadata-directive", "REPLACE")
	h.Set("Content-Type", in.ContentType)
	if in.CacheControl != "" {
		h.Set("Cache-Control", in.CacheControl)
	}
	var etag string
	err := c.do(ctx, in.DstBucket, http.MethodPut, "CopyObject", in.DstKey, "", h, nil, func(r *httpclient.Response) error {
		// CopyObject 可能在返回 200 之后才失败，错误放在应答体里。
		if e := bodyError(r); e != nil {
			return e
		}
		var v struct {
			XMLName xml.Name
			ETag    string `xml:"ETag"`
		}
		if err := xml.Unmarshal(r.Body, &v); err != nil || v.XMLName.Local != "CopyObjectResult" || v.ETag == "" {
			return fmt.Errorf("decode CopyObjectResult: %w", err)
		}
		etag = v.ETag
		return nil
	})
	if errors.Is(err, objectstore.ErrPreconditionFailed) {
		if _, herr := c.Head(ctx, in.DstBucket, in.DstKey); herr == nil {
			return "", fmt.Errorf("%w: %w", objectstore.ErrAlreadyExists, err)
		} else if !errors.Is(herr, objectstore.ErrNotFound) {
			return "", fmt.Errorf("s3: copy precondition failed, then head destination: %w", herr)
		}
	}
	return etag, err
}

// Put 是 PutObject（覆盖已有对象），只给前提检查的探测用。
func (c *Client) Put(ctx context.Context, bucket, key, contentType string, data []byte) error {
	h := http.Header{}
	h.Set("Content-Type", contentType)
	return c.do(ctx, bucket, http.MethodPut, "PutObject", key, "", h, data, nil)
}

// Delete 是 DeleteObject；对象不存在时同样返回 204。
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

// do 签名并发送一个请求。query 只支持一个不带值的子资源（如 versioning）。
func (c *Client) do(ctx context.Context, name, method, op, key, query string, h http.Header, body []byte, handle func(*httpclient.Response) error) error {
	b, ok := c.buckets[name]
	if !ok {
		return fmt.Errorf("s3: bucket %q was not configured", name)
	}
	path, template := b.prefix+"/"+escapePath(key), "/{key}"
	if key == "" {
		template = "/"
	}
	h.Set("Authorization", c.signer.authorization(method, b.host, path, query, h, payloadHash(body), c.cfg.Now()))
	if query != "" {
		path += "?" + query
		template += "?" + query
	}
	return b.hc.Do(ctx, httpclient.Request{Method: method, Op: op, Template: template, Path: path, Header: h, Body: body}, func(r *httpclient.Response) error {
		if !r.OK() {
			return responseError(r)
		}
		if handle == nil {
			return nil
		}
		return handle(r)
	})
}

type errorBody struct {
	XMLName   xml.Name
	Code      string `xml:"Code"`
	Message   string `xml:"Message"`
	RequestID string `xml:"RequestId"`
}

// bodyError 识别 2xx 应答里的 <Error>。
func bodyError(r *httpclient.Response) error {
	var v errorBody
	if !bytes.Contains(r.Body, []byte("<Error")) || xml.Unmarshal(r.Body, &v) != nil || v.XMLName.Local != "Error" {
		return nil
	}
	return &ServiceError{Status: r.Status, Code: v.Code, Message: v.Message, RequestID: v.RequestID}
}

func responseError(r *httpclient.Response) error {
	e := &ServiceError{Status: r.Status, RequestID: r.Header.Get("x-amz-request-id")}
	var v errorBody
	if xml.Unmarshal(r.Body, &v) == nil {
		e.Code, e.Message = v.Code, v.Message
		if v.RequestID != "" {
			e.RequestID = v.RequestID
		}
	}
	// HEAD 的错误没有应答体，只有状态码。
	if e.Code == "" {
		e.Code = strings.ReplaceAll(http.StatusText(r.Status), " ", "")
	}
	switch {
	case r.Status == http.StatusNotFound && (e.Code == "NoSuchKey" || e.Code == "NotFound"):
		return fmt.Errorf("%w: %w", objectstore.ErrNotFound, e)
	case r.Status == http.StatusPreconditionFailed:
		return fmt.Errorf("%w: %w", objectstore.ErrPreconditionFailed, e)
	}
	return e
}

var _ objectstore.Client = (*Client)(nil)
