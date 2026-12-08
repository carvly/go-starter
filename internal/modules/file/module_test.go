package file

import (
	"bytes"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"app.local/internal/kit/uow/uowtest"
	"app.local/internal/modules/file/domain"
	"app.local/internal/modules/file/domain/domaintest"
	"app.local/internal/platform/objectstore/aliyunoss"
	"app.local/internal/platform/objectstore/aliyunosstest"
)

var avatarPurpose = Purpose{Name: "user_avatar", Uploader: OwnerUser, Public: true, MaxBytes: 1 << 20, MIME: []string{"image/png"}}

func testConfig() Config {
	return Config{
		AliyunOSS: AliyunOSS{AccessKeyID: "ak", AccessKeySecret: "sk", Region: "cn-hangzhou", PrivateBucket: "app-private",
			PublicBucket: "app-public", Endpoint: aliyunosstest.Endpoint},
		PublicBaseURL: "https://files.example-cdn.com",
	}
}

func testS3() S3 {
	return S3{AccessKeyID: "ak", SecretAccessKey: "sk", Region: "us-east-1", PrivateBucket: "app-private", PublicBucket: "app-public"}
}

func newE2E(t *testing.T) (*aliyunosstest.Server, *domain.Service, *Module) {
	t.Helper()
	srv := aliyunosstest.New(t, "ak", "sk", "cn-hangzhou")
	cfg := testConfig()
	o := cfg.AliyunOSS
	c, err := aliyunoss.New(aliyunoss.Config{AccessKeyID: o.AccessKeyID, AccessKeySecret: o.AccessKeySecret, Region: o.Region,
		Endpoint: o.Endpoint, Transport: srv.Transport(), PlainHTTP: true}, o.PrivateBucket, o.PublicBucket)
	if err != nil {
		t.Fatal(err)
	}
	store := newStore(c, cfg)
	purposes := &domain.Purposes{}
	purposes.Add("user", avatarPurpose)
	clock := domaintest.NewClock()
	svc := domain.NewService(domain.Deps{
		Files: domaintest.NewRepository(clock), Counters: domaintest.NewCounters(clock), Store: store,
		Publisher: &domaintest.Publisher{}, UoW: uowtest.Immediate{}, Purposes: purposes, Config: domain.DefaultConfig(),
	})
	m := &Module{Service: svc, cfg: cfg, purposes: purposes, pageOrigins: []string{"https://www.example.com"},
		storageOK: prometheus.NewGauge(prometheus.GaugeOpts{Name: "t"})}
	return srv, svc, m
}

// 整条链路走真实的协议实现和按真实规则验签的假服务器：申请 → 表单直传 → 确认 → 公开对象。
func TestEndToEnd_UploadCompleteAndPublish(t *testing.T) {
	srv, svc, _ := newE2E(t)
	ctx := t.Context()
	owner := domain.Owner{Kind: domain.OwnerUser, ID: "0193c3a0-0000-7000-8000-000000000001"}
	data := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{7}, 100)...)
	up, err := svc.CreateUpload(ctx, domain.UploadRequest{Owner: owner, Purpose: "user_avatar", ContentType: "image/png", Size: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Complete(ctx, owner, up.File.ID); !errors.Is(err, domain.ErrNotUploaded) {
		t.Fatalf("直传之前确认 error = %v", err)
	}
	status, err := srv.Upload(ctx, up.URL, up.Fields, "application/octet-stream", data)
	if err != nil || status != http.StatusNoContent {
		t.Fatalf("直传 = %d %v", status, err)
	}
	f, err := svc.Complete(ctx, owner, up.File.ID)
	if err != nil {
		t.Fatal(err)
	}
	o, ok := srv.Object("app-public", f.ObjectKey)
	if !ok || !bytes.Equal(o.Data, data) || o.ETag != f.ETag || o.ContentType != "image/png" || o.CacheControl != "public, max-age=86400" {
		t.Fatalf("公开对象 = %+v %v, files = %+v", o, ok, f)
	}
	if got := svc.PublicURL(f); got != "https://files.example-cdn.com/"+f.ObjectKey {
		t.Errorf("PublicURL = %s", got)
	}

	// 确认后用同一组 fields 再上传另一份同大小、同类型的内容，再确认：公开对象不变。
	other := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{8}, 100)...)
	srv.Put("app-private", domain.StagingKey(f.ID), "image/png", other)
	if _, err := svc.Complete(ctx, owner, up.File.ID); err != nil {
		t.Fatal(err)
	}
	if o, _ := srv.Object("app-public", f.ObjectKey); !bytes.Equal(o.Data, data) {
		t.Error("公开对象被换掉了")
	}
}

func TestCheckStartup(t *testing.T) {
	expectPanic := func(t *testing.T, m *Module, want string) {
		t.Helper()
		defer func() {
			r := recover()
			if r == nil || !strings.Contains(r.(string), want) {
				t.Errorf("panic = %v, want containing %q", r, want)
			}
		}()
		m.checkStartup()
	}
	t.Run("通过", func(t *testing.T) {
		_, _, m := newE2E(t)
		m.checkStartup()
	})
	t.Run("Bucket 开过版本控制", func(t *testing.T) {
		srv, _, m := newE2E(t)
		srv.SetVersioning("app-private", "Suspended")
		expectPanic(t, m, "versioning of the private bucket is Suspended")
	})
	t.Run("查询失败", func(t *testing.T) {
		srv, _, m := newE2E(t)
		srv.Close()
		expectPanic(t, m, "query versioning")
	})
	t.Run("公开域名与页面同站", func(t *testing.T) {
		_, _, m := newE2E(t)
		m.cfg.PublicBaseURL = "https://static.example.com"
		expectPanic(t, m, "same site")
	})
	t.Run("登记了公开用途却没配公开 Bucket", func(t *testing.T) {
		_, _, m := newE2E(t)
		m.cfg.AliyunOSS.PublicBucket = ""
		expectPanic(t, m, "ALIYUN_OSS_PUBLIC_BUCKET")
	})
	t.Run("没配服务商时不检查", func(t *testing.T) {
		_, _, m := newE2E(t)
		m.cfg = Config{}
		m.checkStartup()
	})
}

func TestConfigValidate(t *testing.T) {
	ok := testConfig()
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Config){
		"只配一部分":         func(c *Config) { c.AliyunOSS.Region = "" },
		"公开 Bucket 缺域名": func(c *Config) { c.PublicBaseURL = "" },
		"公开私有同一个":       func(c *Config) { c.AliyunOSS.PublicBucket = c.AliyunOSS.PrivateBucket },
		"域名不规范":         func(c *Config) { c.PublicBaseURL = "https://files.example-cdn.com/" },
		"配额为负":          func(c *Config) { c.UserDailyBytes = -1 },
		"没服务商却配了域名":     func(c *Config) { *c = Config{PublicBaseURL: "https://files.example-cdn.com"} },
		"两个服务商都配了":      func(c *Config) { c.S3 = testS3() },
		"S3 只配一部分":      func(c *Config) { c.AliyunOSS = AliyunOSS{}; c.S3 = testS3(); c.S3.SecretAccessKey = "" },
		"S3 地址带路径": func(c *Config) {
			c.AliyunOSS = AliyunOSS{}
			c.S3 = testS3()
			c.S3.Endpoint = "https://s3.example.com/x"
		},
		"S3 公开 Bucket 缺域名": func(c *Config) { c.AliyunOSS = AliyunOSS{}; c.S3 = testS3(); c.PublicBaseURL = "" },
	} {
		c := testConfig()
		mutate(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: Validate 没有报错", name)
		}
	}
	if err := (Config{}).Validate(); err != nil {
		t.Errorf("完全不配时 Validate = %v", err)
	}
	s3only := Config{S3: testS3(), PublicBaseURL: "https://files.example-cdn.com"}
	if err := s3only.Validate(); err != nil {
		t.Errorf("只配 S3 时 Validate = %v", err)
	}
	if !s3only.StorageConfigured() || !s3only.publicBucket() {
		t.Error("只配 S3 时没有识别出服务商")
	}
	if r := s3only.Redacted(); r["s3_secret_access_key"] != "***" {
		t.Errorf("S3 密钥没有脱敏: %v", r["s3_secret_access_key"])
	}
	if r := ok.Redacted(); r["aliyun_oss_access_key_secret"] != "***" {
		t.Errorf("密钥没有脱敏: %v", r["aliyun_oss_access_key_secret"])
	}
}
