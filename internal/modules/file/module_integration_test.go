//go:build integration

package file

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"app.local/internal/kit/uow/uowtest"
	"app.local/internal/modules/file/domain"
	"app.local/internal/modules/file/domain/domaintest"
	"app.local/internal/platform/objectstore/s3/s3test"
)

// newMinIO 用 S3_* 的配置接真实的 MinIO：协议路径（表单直传、HEAD、带条件的读和复制）是真的。
func newMinIO(t *testing.T) (*s3test.Server, *domain.Service, *Module) {
	t.Helper()
	srv := s3test.Start(t)
	cfg := Config{
		S3: S3{AccessKeyID: s3test.AccessKeyID, SecretAccessKey: s3test.SecretAccessKey, Region: s3test.Region,
			PrivateBucket: srv.Bucket(t), PublicBucket: srv.Bucket(t), Endpoint: srv.Endpoint, PathStyle: true},
		PublicBaseURL: "https://files.example-cdn.com",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	purposes := &domain.Purposes{}
	purposes.Add("user", avatarPurpose)
	clock := domaintest.NewClock()
	svc := domain.NewService(domain.Deps{
		Files: domaintest.NewRepository(clock), Counters: domaintest.NewCounters(clock), Store: newStore(newClient(cfg, nil), cfg),
		Publisher: &domaintest.Publisher{}, UoW: uowtest.Immediate{}, Purposes: purposes, Config: domain.DefaultConfig(),
	})
	m := &Module{Service: svc, cfg: cfg, purposes: purposes, pageOrigins: []string{"https://www.example.com"},
		storageOK: prometheus.NewGauge(prometheus.GaugeOpts{Name: "t"})}
	return srv, svc, m
}

func TestS3_UploadCompleteAndPublish(t *testing.T) {
	_, svc, _ := newMinIO(t)
	ctx := t.Context()
	owner := domain.Owner{Kind: domain.OwnerUser, ID: "0193c3a0-0000-7000-8000-000000000001"}
	data := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{7}, 100)...)
	up, err := svc.CreateUpload(ctx, domain.UploadRequest{Owner: owner, Purpose: "user_avatar", ContentType: "image/png", Size: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	if got := browserUpload(t, up.URL, up.Fields, data); got != http.StatusNoContent {
		t.Fatalf("直传 status = %d", got)
	}
	f, err := svc.Complete(ctx, owner, up.File.ID)
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != domain.StatusReady || f.MIME != "image/png" || f.Size != int64(len(data)) || f.ETag == "" {
		t.Errorf("文件 = %+v", f)
	}
	again, err := svc.Complete(ctx, owner, up.File.ID)
	if err != nil || again.ETag != f.ETag {
		t.Errorf("重复确认 = %+v %v", again, err)
	}
}

// MinIO 社区版在 CopyObject 上忽略 If-None-Match，正式对象会被覆盖：启动检查必须实测出来并拒绝启动。
func TestS3_StartupRejectsProviderIgnoringOverwriteProtection(t *testing.T) {
	_, _, m := newMinIO(t)
	defer func() {
		r := recover()
		if s, _ := r.(string); !strings.Contains(s, "not supported") {
			t.Errorf("panic = %v, want 服务商不受支持", r)
		}
	}()
	m.checkStartup()
}

func browserUpload(t *testing.T, postURL string, fields map[string]string, data []byte) int {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		_ = mw.WriteField(k, fields[k])
	}
	fw, _ := mw.CreateFormFile("file", "upload.png")
	_, _ = fw.Write(data)
	_ = mw.Close()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, postURL, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}
