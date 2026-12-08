package aliyunoss

import (
	"net/http"
	"net/url"
	"testing"
	"time"
)

// 用例摘自 aliyun/alibabacloud-oss-go-sdk-v2 的 oss/signer/signer_test.go（commit 451e264d7699a0b986b79ded91b34d22d4238e6a，
// TestV4AuthHeader、TestV4AuthHeaderWithAdditionalHeaders）：输入和期望的 Authorization 原样照抄，作为签名的外部基准。
func sdkRequest() (http.Header, string) {
	h := http.Header{}
	h.Set("x-oss-head1", "value")
	h.Set("abc", "value")
	h.Set("ZAbc", "value")
	h.Set("XYZ", "value")
	h.Set("content-type", "text/plain")
	q := url.Values{}
	q.Add("param1", "value1")
	q.Add("+param1", "value3")
	q.Add("|param1", "value4")
	q.Add("+param2", "")
	q.Add("|param2", "")
	q.Add("param2", "")
	return h, q.Encode()
}

func TestSigner_MatchesSDKVectors(t *testing.T) {
	s := signer{accessKeyID: "ak", accessKeySecret: "sk", region: "cn-hangzhou"}
	for _, tc := range []struct {
		name       string
		at         int64
		additional []string
		want       string
	}{
		{"TestV4AuthHeader", 1702743657, nil,
			"OSS4-HMAC-SHA256 Credential=ak/20231216/cn-hangzhou/oss/aliyun_v4_request,Signature=e21d18daa82167720f9b1047ae7e7f1ce7cb77a31e8203a7d5f4624fa0284afe"},
		{"TestV4AuthHeaderWithAdditionalHeaders", 1702747512, []string{"ZAbc", "abc"},
			"OSS4-HMAC-SHA256 Credential=ak/20231216/cn-hangzhou/oss/aliyun_v4_request,AdditionalHeaders=abc;zabc,Signature=4a4183c187c07c8947db7620deb0a6b38d9fbdd34187b6dbaccb316fa251212f"},
		{"默认签名的头和不存在的头不进 AdditionalHeaders", 1702747512, []string{"x-oss-no-exist", "ZAbc", "x-oss-head1", "abc"},
			"OSS4-HMAC-SHA256 Credential=ak/20231216/cn-hangzhou/oss/aliyun_v4_request,AdditionalHeaders=abc;zabc,Signature=4a4183c187c07c8947db7620deb0a6b38d9fbdd34187b6dbaccb316fa251212f"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, q := sdkRequest()
			got := s.authorization(http.MethodPut, "bucket", "1234+-/123/1.txt", q, h, tc.additional, time.Unix(tc.at, 0))
			if got != tc.want {
				t.Errorf("authorization =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

func TestCanonicalURI(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"bucket", "1234+-/123/1.txt"}: "/bucket/1234%2B-/123/1.txt",
		{"bucket", ""}:                 "/bucket/",
		{"", ""}:                       "/",
	} {
		if got := canonicalURI(in[0], in[1]); got != want {
			t.Errorf("canonicalURI(%q) = %q, want %q", in, got, want)
		}
	}
	if got := canonicalQuery("versioning"); got != "versioning" {
		t.Errorf("canonicalQuery(versioning) = %q", got)
	}
}
