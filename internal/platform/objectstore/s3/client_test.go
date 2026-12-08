package s3

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"app.local/internal/platform/objectstore"
)

type stubTransport func(*http.Request) *http.Response

func (f stubTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }

func respond(status int, header map[string]string, body string) *http.Response {
	h := http.Header{}
	for k, v := range header {
		h.Set(k, v)
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
}

func stubClient(t *testing.T, rt stubTransport) *Client {
	t.Helper()
	c, err := New(Config{AccessKeyID: "ak", SecretAccessKey: "sk", Region: "us-east-1", Transport: rt}, "src", "dst")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var copyReq = objectstore.CopyRequest{SrcBucket: "src", SrcKey: "staging/f1", IfMatch: `"e1"`, DstBucket: "dst", DstKey: "a/f1.png", ContentType: "image/png"}

const preconditionFailed = `<?xml version="1.0" encoding="UTF-8"?><Error><Code>PreconditionFailed</Code><Message>At least one of the pre-conditions you specified did not hold</Message></Error>`

// S3 对源 ETag 条件和目标 If-None-Match 不满足都返回 412，Copy 靠事后 HEAD 目标区分。
func TestCopy_DisambiguatesPreconditionFailed(t *testing.T) {
	for _, tc := range []struct {
		name       string
		headStatus int
		want       error
		notWant    error
	}{
		{"目标存在", http.StatusOK, objectstore.ErrAlreadyExists, nil},
		{"目标不存在", http.StatusNotFound, objectstore.ErrPreconditionFailed, objectstore.ErrAlreadyExists},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent []*http.Request
			c := stubClient(t, func(r *http.Request) *http.Response {
				sent = append(sent, r)
				if r.Method == http.MethodHead {
					return respond(tc.headStatus, map[string]string{"Content-Length": "3", "ETag": `"e2"`}, "")
				}
				return respond(http.StatusPreconditionFailed, nil, preconditionFailed)
			})
			_, err := c.Copy(t.Context(), copyReq)
			if !errors.Is(err, tc.want) || (tc.notWant != nil && errors.Is(err, tc.notWant)) {
				t.Errorf("Copy error = %v, want %v", err, tc.want)
			}
			copyHdr := sent[0].Header
			if copyHdr.Get("If-None-Match") != "*" || copyHdr.Get("x-amz-copy-source-if-match") != `"e1"` ||
				copyHdr.Get("x-amz-copy-source") != "/src/staging/f1" || copyHdr.Get("x-amz-metadata-directive") != "REPLACE" {
				t.Errorf("复制请求头 = %v", copyHdr)
			}
			if len(sent) != 2 || sent[1].Method != http.MethodHead || sent[1].URL.Host != "dst.s3.us-east-1.amazonaws.com" {
				t.Errorf("412 之后没有 HEAD 目标: %d 个请求", len(sent))
			}
		})
	}
}

// CopyObject 可能在返回 200 之后才失败，错误在应答体里。
func TestCopy_ErrorInOKResponse(t *testing.T) {
	c := stubClient(t, func(*http.Request) *http.Response {
		return respond(http.StatusOK, nil, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>InternalError</Code><Message>We encountered an internal error.</Message></Error>`)
	})
	_, err := c.Copy(t.Context(), copyReq)
	var se *ServiceError
	if !errors.As(err, &se) || se.Code != "InternalError" {
		t.Errorf("Copy error = %v, want InternalError", err)
	}
}

func TestPresignPost_Addressing(t *testing.T) {
	virtual, _ := New(Config{AccessKeyID: "ak", SecretAccessKey: "sk", Region: "eu-west-1"}, "b")
	path, _ := New(Config{AccessKeyID: "ak", SecretAccessKey: "sk", Region: "us-east-1", Endpoint: "http://127.0.0.1:9000", PathStyle: true}, "b")
	for c, want := range map[*Client]string{virtual: "https://b.s3.eu-west-1.amazonaws.com/", path: "http://127.0.0.1:9000/b/"} {
		u, fields, err := c.PresignPost(objectstore.PostPolicy{Bucket: "b", Key: "staging/f1", ContentType: "image/png", Size: 3})
		if err != nil || u != want || fields["key"] != "staging/f1" || fields["Content-Type"] != "image/png" {
			t.Errorf("PresignPost = %s %v %v, want %s", u, fields, err, want)
		}
	}
}

func TestConfigValidate(t *testing.T) {
	for name, cfg := range map[string]Config{
		"缺 secret":   {AccessKeyID: "ak", Region: "us-east-1"},
		"地址没 scheme": {AccessKeyID: "ak", SecretAccessKey: "sk", Region: "us-east-1", Endpoint: "s3.example.com"},
		"地址带路径":      {AccessKeyID: "ak", SecretAccessKey: "sk", Region: "us-east-1", InternalEndpoint: "https://s3.example.com/a"},
	} {
		if err := cfg.Validate(); err == nil {
			t.Errorf("%s: Validate 没有报错", name)
		}
	}
}
