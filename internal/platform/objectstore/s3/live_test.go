//go:build s3live

package s3_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"
	"time"
	"uuid"

	"app.local/internal/platform/objectstore"
	"app.local/internal/platform/objectstore/s3"
)

// 真实服务测试，不进 CI：go test -tags s3live ./internal/platform/objectstore/s3/...
// S3_TEST_ACCESS_KEY_ID、S3_TEST_SECRET_ACCESS_KEY、S3_TEST_REGION、S3_TEST_PRIVATE_BUCKET、S3_TEST_PUBLIC_BUCKET 指向一套
// 从未开启过版本控制的测试 Bucket；S3_TEST_ENDPOINT、S3_TEST_PATH_STYLE=true 可选（非 AWS 的服务商）。发版前、服务商
// 协议变更时、要核对一家新的服务商是否可用时手动跑。
func TestLive(t *testing.T) {
	env := func(name string) string {
		v := os.Getenv(name)
		if v == "" {
			t.Skipf("%s is not set", name)
		}
		return v
	}
	cfg := s3.Config{
		AccessKeyID: env("S3_TEST_ACCESS_KEY_ID"), SecretAccessKey: env("S3_TEST_SECRET_ACCESS_KEY"), Region: env("S3_TEST_REGION"),
		Endpoint: os.Getenv("S3_TEST_ENDPOINT"), PathStyle: os.Getenv("S3_TEST_PATH_STYLE") == "true",
	}
	priv, pub := env("S3_TEST_PRIVATE_BUCKET"), env("S3_TEST_PUBLIC_BUCKET")
	c, err := s3.New(cfg, priv, pub)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for _, b := range []string{priv, pub} {
		v, err := c.Versioning(ctx, b)
		if err != nil || v != "" {
			t.Fatalf("Bucket %s 的版本控制 = %q %v：测试要求从未开启过", b, v, err)
		}
	}

	id := uuid.NewV7().String()
	staging, dst := "staging/"+id, "live-test/"+id+".png"
	// t.Context() 在 Cleanup 执行前已取消，清理要用独立的 context。
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, o := range []struct{ bucket, key string }{{priv, staging}, {priv, "staging/other-" + id}, {priv, "staging/probe-" + id + "-src"}, {priv, "staging/probe-" + id + "-dst"}, {pub, dst}} {
			if err := c.Delete(ctx, o.bucket, o.key); err != nil {
				t.Errorf("清理 %s/%s 失败，需要手动删除: %v", o.bucket, o.key, err)
			}
		}
	})
	post := func(key, contentType string, expires time.Time, data []byte) int {
		t.Helper()
		u, fields, err := c.PresignPost(objectstore.PostPolicy{Bucket: priv, Key: staging, ContentType: "image/png", Size: int64(len(png)), Expires: expires})
		if err != nil {
			t.Fatal(err)
		}
		fields["key"], fields["Content-Type"] = key, contentType
		return upload(t, u, fields, data)
	}
	valid := time.Now().Add(5 * time.Minute)
	if got := post(staging, "image/png", valid, png); got != http.StatusNoContent {
		t.Fatalf("直传 status = %d", got)
	}
	for name, got := range map[string]int{
		"改 key": post("staging/other-"+id, "image/png", valid, png),
		"改类型":   post(staging, "text/html", valid, png),
		"超大小":   post(staging, "image/png", valid, append(png, 'x')),
		"已过期":   post(staging, "image/png", time.Now().Add(-time.Minute), png),
	} {
		if got == http.StatusNoContent {
			t.Errorf("%s: 直传被接受", name)
		}
	}

	info, err := c.Head(ctx, priv, staging)
	if err != nil {
		t.Fatal(err)
	}
	if info.ContentType != "image/png" || info.Size != int64(len(png)) {
		t.Errorf("Head = %+v", info)
	}
	if _, err := c.GetRange(ctx, priv, staging, `"00000000000000000000000000000000"`, 8); !errors.Is(err, objectstore.ErrPreconditionFailed) {
		t.Errorf("ETag 不符的 GetRange error = %v", err)
	}
	cp := objectstore.CopyRequest{SrcBucket: priv, SrcKey: staging, IfMatch: info.ETag, DstBucket: pub, DstKey: dst,
		ContentType: "image/png", CacheControl: "public, max-age=86400"}
	stale := cp
	stale.IfMatch = `"00000000000000000000000000000000"`
	if _, err := c.Copy(ctx, stale); !errors.Is(err, objectstore.ErrPreconditionFailed) || errors.Is(err, objectstore.ErrAlreadyExists) {
		t.Errorf("源 ETag 不符的 Copy error = %v", err)
	}
	etag, err := c.Copy(ctx, cp)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Head(ctx, pub, dst)
	if err != nil || got.ETag != etag || got.ContentType != "image/png" {
		t.Errorf("复制后的目标 = %+v %v, Copy 返回的 ETag %s", got, err, etag)
	}
	if _, err := c.Copy(ctx, cp); !errors.Is(err, objectstore.ErrAlreadyExists) {
		t.Errorf("第二次正式复制 error = %v, want ErrAlreadyExists（服务商不执行 If-None-Match 时不能使用）", err)
	}
	if after, _ := c.Head(ctx, pub, dst); after.ETag != etag {
		t.Errorf("目标被覆盖: %+v", after)
	}

	// 与 file 启动检查相同的探测：写两个对象，把一个复制到另一个上，必须报已存在。
	psrc, pdst := "staging/probe-"+id+"-src", "staging/probe-"+id+"-dst"
	for _, k := range []string{psrc, pdst} {
		if err := c.Put(ctx, priv, k, "text/plain", []byte(k)); err != nil {
			t.Fatal(err)
		}
	}
	pi, err := c.Head(ctx, priv, psrc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Copy(ctx, objectstore.CopyRequest{SrcBucket: priv, SrcKey: psrc, IfMatch: pi.ETag, DstBucket: priv, DstKey: pdst, ContentType: "text/plain"}); !errors.Is(err, objectstore.ErrAlreadyExists) {
		t.Errorf("探测复制 error = %v, want ErrAlreadyExists", err)
	}

	if err := c.Delete(ctx, pub, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Head(ctx, pub, dst); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("删除后 Head error = %v", err)
	}
}
