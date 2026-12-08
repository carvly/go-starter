//go:build integration

package s3_test

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"app.local/internal/platform/objectstore"
	"app.local/internal/platform/objectstore/s3"
	"app.local/internal/platform/objectstore/s3/s3test"
)

func setup(t *testing.T) (*s3test.Server, *s3.Client, string, string) {
	t.Helper()
	srv := s3test.Start(t)
	private, public := srv.Bucket(t), srv.Bucket(t)
	c, err := s3.New(s3.Config{AccessKeyID: s3test.AccessKeyID, SecretAccessKey: s3test.SecretAccessKey, Region: s3test.Region,
		Endpoint: srv.Endpoint, PathStyle: true}, private, public)
	if err != nil {
		t.Fatal(err)
	}
	return srv, c, private, public
}

func TestPresignPost_UploadsOnlyTheLockedKeySizeAndType(t *testing.T) {
	_, c, private, _ := setup(t)
	post := func(expires time.Time, mutate func(map[string]string), data []byte) int {
		t.Helper()
		u, fields, err := c.PresignPost(objectstore.PostPolicy{Bucket: private, Key: "staging/f1", ContentType: "image/png", Size: int64(len(png)), Expires: expires})
		if err != nil {
			t.Fatal(err)
		}
		if mutate != nil {
			mutate(fields)
		}
		return upload(t, u, fields, data)
	}
	valid := time.Now().Add(10 * time.Minute)
	if got := post(valid, nil, png); got != http.StatusNoContent {
		t.Fatalf("直传 status = %d, want 204", got)
	}
	o, err := c.Head(t.Context(), private, "staging/f1")
	if err != nil || o.ContentType != "image/png" || o.Size != int64(len(png)) {
		t.Fatalf("Head = %+v %v", o, err)
	}
	for name, tc := range map[string]struct {
		expires time.Time
		mutate  func(map[string]string)
		data    []byte
	}{
		"改 key":     {valid, func(f map[string]string) { f["key"] = "user_avatar/2026/12/x.png" }, png},
		"改类型":       {valid, func(f map[string]string) { f["Content-Type"] = "text/html" }, png},
		"大小不符":      {valid, nil, append(png, 'x')},
		"篡改 policy": {valid, func(f map[string]string) { f["policy"] = f["policy"][:len(f["policy"])-4] + "AAA=" }, png},
		"已过期":       {time.Now().Add(-time.Minute), nil, png},
	} {
		if got := post(tc.expires, tc.mutate, tc.data); got == http.StatusNoContent {
			t.Errorf("%s: 直传被接受", name)
		}
	}
	if _, err := c.Head(t.Context(), private, "user_avatar/2026/12/x.png"); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("改 key 的直传写进了对象: %v", err)
	}
}

func TestObjectOperations(t *testing.T) {
	_, c, private, public := setup(t)
	ctx := t.Context()
	u, fields, _ := c.PresignPost(objectstore.PostPolicy{Bucket: private, Key: "staging/f1", ContentType: "image/png", Size: int64(len(png)), Expires: time.Now().Add(time.Minute)})
	if got := upload(t, u, fields, png); got != http.StatusNoContent {
		t.Fatalf("直传 status = %d", got)
	}
	src, err := c.Head(ctx, private, "staging/f1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Head(ctx, private, "staging/missing"); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("Head 不存在 error = %v", err)
	}

	head, err := c.GetRange(ctx, private, "staging/f1", src.ETag, 8)
	if err != nil || string(head) != "\x89PNG\r\n\x1a\n" {
		t.Errorf("GetRange = %q %v", head, err)
	}
	if all, err := c.GetRange(ctx, private, "staging/f1", src.ETag, 512); err != nil || len(all) != len(png) {
		t.Errorf("对象比 n 短时 GetRange = %d %v", len(all), err)
	}
	if _, err := c.GetRange(ctx, private, "staging/f1", `"00000000000000000000000000000000"`, 8); !errors.Is(err, objectstore.ErrPreconditionFailed) {
		t.Errorf("ETag 不符时 GetRange error = %v", err)
	}

	cp := objectstore.CopyRequest{SrcBucket: private, SrcKey: "staging/f1", IfMatch: src.ETag, DstBucket: public,
		DstKey: "user_avatar/2026/12/f1.png", ContentType: "image/png", CacheControl: "public, max-age=86400"}
	stale := cp
	stale.IfMatch, stale.DstKey = `"00000000000000000000000000000000"`, "user_avatar/2026/12/f2.png"
	if _, err := c.Copy(ctx, stale); !errors.Is(err, objectstore.ErrPreconditionFailed) || errors.Is(err, objectstore.ErrAlreadyExists) {
		t.Errorf("源 ETag 不符时 Copy error = %v", err)
	}
	if _, err := c.Head(ctx, public, stale.DstKey); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("源 ETag 不符时仍然复制了: %v", err)
	}
	etag, err := c.Copy(ctx, cp)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := c.Head(ctx, public, cp.DstKey)
	if err != nil || dst.ETag != etag || dst.ContentType != "image/png" || dst.Size != int64(len(png)) {
		t.Errorf("Copy etag = %s, 目标 = %+v %v", etag, dst, err)
	}

	// MinIO 社区版忽略 CopyObject 的 If-None-Match（目标已存在时照样覆盖），"已存在"的分支由 client_test.go 的桩和
	// s3live 测试覆盖；file 的启动检查会实测出这一点并拒绝启动（见 file 模块的集成测试）。

	if err := c.Delete(ctx, public, cp.DstKey); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, public, cp.DstKey); err != nil {
		t.Errorf("删除不存在的对象 error = %v", err)
	}
	if _, err := c.Head(ctx, public, cp.DstKey); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("删除后 Head error = %v", err)
	}
	if _, err := c.Copy(ctx, objectstore.CopyRequest{SrcBucket: private, SrcKey: "staging/missing", IfMatch: src.ETag, DstBucket: public, DstKey: "k", ContentType: "image/png"}); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("源不存在时 Copy error = %v", err)
	}
}

func TestVersioning(t *testing.T) {
	srv, c, private, _ := setup(t)
	for _, step := range []struct{ action, want string }{{"", ""}, {"enable", "Enabled"}, {"suspend", "Suspended"}} {
		if step.action != "" {
			srv.SetVersioning(t, private, step.action)
		}
		got, err := c.Versioning(t.Context(), private)
		if err != nil || got != step.want {
			t.Errorf("Versioning = %q %v, want %q", got, err, step.want)
		}
	}
}

func TestServiceErrors(t *testing.T) {
	srv, _, private, _ := setup(t)
	bad, err := s3.New(s3.Config{AccessKeyID: s3test.AccessKeyID, SecretAccessKey: "wrong", Region: s3test.Region, Endpoint: srv.Endpoint, PathStyle: true}, private)
	if err != nil {
		t.Fatal(err)
	}
	_, err = bad.Versioning(t.Context(), private)
	var se *s3.ServiceError
	if !errors.As(err, &se) || se.Code != "SignatureDoesNotMatch" {
		t.Errorf("签名错误 error = %v", err)
	}
	if _, err := bad.Head(t.Context(), private, "staging/f1"); err == nil || errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("签名错误的 HEAD 被当成对象不存在: %v", err)
	}
}
