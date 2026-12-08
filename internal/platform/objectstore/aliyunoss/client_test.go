package aliyunoss_test

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"app.local/internal/platform/objectstore"
	"app.local/internal/platform/objectstore/aliyunoss"
	"app.local/internal/platform/objectstore/aliyunosstest"
)

const (
	private = "private-bucket"
	public  = "public-bucket"
)

func newClient(t *testing.T, srv *aliyunosstest.Server, secret string) *aliyunoss.Client {
	t.Helper()
	c, err := aliyunoss.New(aliyunoss.Config{
		AccessKeyID: srv.AccessKeyID, AccessKeySecret: secret, Region: srv.Region,
		Endpoint: aliyunosstest.Endpoint, PlainHTTP: true, Transport: srv.Transport(),
	}, private, public)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func setup(t *testing.T) (*aliyunosstest.Server, *aliyunoss.Client) {
	srv := aliyunosstest.New(t, "ak", "sk", "cn-hangzhou")
	return srv, newClient(t, srv, "sk")
}

var png = []byte("\x89PNG\r\n\x1a\n0123456789")

func TestPresignPost_UploadsOnlyTheLockedKeyAndSize(t *testing.T) {
	srv, c := setup(t)
	post := func(mutate func(map[string]string), data []byte) int {
		t.Helper()
		u, fields, err := c.PresignPost(objectstore.PostPolicy{Bucket: private, Key: "staging/f1", ContentType: "image/png", Size: int64(len(png)), Expires: time.Now().Add(10 * time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		if mutate != nil {
			mutate(fields)
		}
		status, err := srv.Upload(t.Context(), u, fields, "application/octet-stream", data)
		if err != nil {
			t.Fatal(err)
		}
		return status
	}
	if got := post(nil, png); got != http.StatusNoContent {
		t.Fatalf("直传 status = %d, want 204", got)
	}
	o, ok := srv.Object(private, "staging/f1")
	if !ok || o.ContentType != "image/png" {
		t.Fatalf("对象 = %+v %v；x-oss-content-type 应覆盖 file 分段的类型", o, ok)
	}
	if !srv.PostForbidOverwrite {
		t.Error("表单没有带 x-oss-forbid-overwrite")
	}
	for name, tc := range map[string]struct {
		mutate func(map[string]string)
		data   []byte
	}{
		"改 key":     {func(f map[string]string) { f["key"] = "user_avatar/2026/12/x.png" }, png},
		"大小不符":      {nil, append(png, 'x')},
		"篡改 policy": {func(f map[string]string) { f["policy"] = f["policy"][:len(f["policy"])-4] + "AAA=" }, png},
	} {
		if got := post(tc.mutate, tc.data); got == http.StatusNoContent {
			t.Errorf("%s: 直传被接受", name)
		}
	}
	srv.Now = func() time.Time { return time.Now().Add(11 * time.Minute) }
	if got := post(nil, png); got == http.StatusNoContent {
		t.Error("过期的 policy 被接受")
	}
}

func TestObjectOperations(t *testing.T) {
	srv, c := setup(t)
	ctx := t.Context()
	srv.Put(private, "staging/f1", "image/png", png)
	src, _ := srv.Object(private, "staging/f1")

	info, err := c.Head(ctx, private, "staging/f1")
	if err != nil {
		t.Fatal(err)
	}
	if info.ETag != src.ETag || info.Size != int64(len(png)) || info.ContentType != "image/png" {
		t.Errorf("Head = %+v", info)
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
	if _, err := c.GetRange(ctx, private, "staging/f1", `"OTHER"`, 8); !errors.Is(err, objectstore.ErrPreconditionFailed) {
		t.Errorf("ETag 不符时 GetRange error = %v", err)
	}

	cp := objectstore.CopyRequest{SrcBucket: private, SrcKey: "staging/f1", IfMatch: src.ETag, DstBucket: public,
		DstKey: "user_avatar/2026/12/f1.png", ContentType: "image/png", CacheControl: "public, max-age=86400"}
	etag, err := c.Copy(ctx, cp)
	if err != nil {
		t.Fatal(err)
	}
	dst, _ := srv.Object(public, cp.DstKey)
	if etag != dst.ETag || dst.CacheControl != "public, max-age=86400" || dst.ContentType != "image/png" {
		t.Errorf("Copy etag = %s, 目标 = %+v", etag, dst)
	}
	if _, err := c.Copy(ctx, cp); !errors.Is(err, objectstore.ErrAlreadyExists) {
		t.Errorf("第二次复制 error = %v, want ErrAlreadyExists", err)
	}
	stale := cp
	stale.IfMatch, stale.DstKey = `"OTHER"`, "user_avatar/2026/12/f2.png"
	if _, err := c.Copy(ctx, stale); !errors.Is(err, objectstore.ErrPreconditionFailed) {
		t.Errorf("源 ETag 不符时 Copy error = %v", err)
	}
	if _, ok := srv.Object(public, stale.DstKey); ok {
		t.Error("源 ETag 不符时仍然复制了")
	}

	if err := c.Delete(ctx, public, cp.DstKey); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, public, cp.DstKey); err != nil {
		t.Errorf("删除不存在的对象 error = %v", err)
	}
	if _, ok := srv.Object(public, cp.DstKey); ok {
		t.Error("删除后对象还在")
	}
}

// 版本控制开启或暂停时禁止覆盖失效：这正是启动时必须拒绝这种 Bucket 的原因。
func TestVersioning(t *testing.T) {
	srv, c := setup(t)
	for _, status := range []string{"", "Enabled", "Suspended"} {
		srv.SetVersioning(public, status)
		got, err := c.Versioning(t.Context(), public)
		if err != nil || got != status {
			t.Errorf("Versioning = %q %v, want %q", got, err, status)
		}
	}
	srv.Put(private, "staging/f1", "image/png", png)
	src, _ := srv.Object(private, "staging/f1")
	cp := objectstore.CopyRequest{SrcBucket: private, SrcKey: "staging/f1", IfMatch: src.ETag, DstBucket: public, DstKey: "k", ContentType: "image/png"}
	if _, err := c.Copy(t.Context(), cp); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Copy(t.Context(), cp); err != nil {
		t.Errorf("版本控制暂停时第二次复制 error = %v（假服务器应模拟禁止覆盖失效）", err)
	}
}

func TestServiceErrors(t *testing.T) {
	srv, _ := setup(t)
	bad := newClient(t, srv, "wrong-secret")
	_, err := bad.Head(t.Context(), private, "staging/f1")
	var se *aliyunoss.ServiceError
	if !errors.As(err, &se) || se.Code != "SignatureDoesNotMatch" || se.ErrorType() != "SignatureDoesNotMatch" {
		t.Errorf("签名错误 error = %v", err)
	}
	if errors.Is(err, objectstore.ErrNotFound) {
		t.Error("签名错误被当成对象不存在")
	}
	if _, err := bad.Versioning(t.Context(), "other-bucket"); err == nil {
		t.Error("未配置的 Bucket 没有报错")
	}
}

func TestConfigValidate(t *testing.T) {
	if _, err := aliyunoss.New(aliyunoss.Config{AccessKeyID: "ak"}); err == nil {
		t.Error("缺少 secret 和 region 时 New 没有报错")
	}
}
