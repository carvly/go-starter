package s3

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	algorithm      = "AWS4-HMAC-SHA256"
	dateTimeFormat = "20060102T150405Z"
	dateFormat     = "20060102"
	emptyPayload   = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// payloadHash 是请求体的 SHA-256。请求体都很小（多数为空），签真实的哈希而不是 UNSIGNED-PAYLOAD，兼容面更广。
func payloadHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// signer 是 AWS Signature Version 4（服务名 s3），由 signer_test.go 里摘自 AWS 文档的用例固定。
type signer struct {
	accessKeyID     string
	secretAccessKey string
	region          string
}

func (s signer) scope(t time.Time) string {
	return t.UTC().Format(dateFormat) + "/" + s.region + "/s3/aws4_request"
}

func (s signer) credential(t time.Time) string { return s.accessKeyID + "/" + s.scope(t) }

func (s signer) sign(t time.Time, stringToSign string) string {
	k := hmacSHA256([]byte("AWS4"+s.secretAccessKey), t.UTC().Format(dateFormat))
	k = hmacSHA256(k, s.region)
	k = hmacSHA256(k, "s3")
	k = hmacSHA256(k, "aws4_request")
	return hex.EncodeToString(hmacSHA256(k, stringToSign))
}

// authorization 给一个请求签名：设置 x-amz-date、x-amz-content-sha256，返回 Authorization 头的值。host 与实际请求的
// Host 一致（非默认端口要带上），uri 是已编码的路径，rawQuery 是已编码的查询串。h 里的每个头都参与签名，调用方签名之后
// 不能再改它们。
func (s signer) authorization(method, host, uri, rawQuery string, h http.Header, payloadHash string, t time.Time) string {
	h.Set("x-amz-date", t.UTC().Format(dateTimeFormat))
	h.Set("x-amz-content-sha256", payloadHash)
	names, headers := canonicalHeaders(host, h)
	canonical := strings.Join([]string{method, uri, canonicalQuery(rawQuery), headers, names, payloadHash}, "\n")
	sum := sha256.Sum256([]byte(canonical))
	sts := algorithm + "\n" + t.UTC().Format(dateTimeFormat) + "\n" + s.scope(t) + "\n" + hex.EncodeToString(sum[:])
	return algorithm + " Credential=" + s.credential(t) + ",SignedHeaders=" + names + ",Signature=" + s.sign(t, sts)
}

// postSignature 是表单直传的签名：待签字符串就是 Base64 编码后的 policy。
func (s signer) postSignature(t time.Time, base64Policy string) string {
	return s.sign(t, base64Policy)
}

// escapePath 按 SigV4 的 UriEncode 编码对象 key：保留 A-Z a-z 0-9 - . _ ~ 和 /，其余字节编码成大写 %XX。
func escapePath(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '/' || c == '-' || c == '.' || c == '_' || c == '~' || ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte("0123456789ABCDEF"[c>>4])
		b.WriteByte("0123456789ABCDEF"[c&15])
	}
	return b.String()
}

// canonicalQuery 按编码后的参数名排序；没有值的子资源写成 name=。
func canonicalQuery(raw string) string {
	if raw == "" {
		return ""
	}
	var parts []string
	for p := range strings.SplitSeq(raw, "&") {
		if p == "" {
			continue
		}
		k, v, _ := strings.Cut(p, "=")
		parts = append(parts, k+"="+v)
	}
	sort.Strings(parts)
	return strings.Join(parts, "&")
}

func canonicalHeaders(host string, h http.Header) (names, headers string) {
	values := map[string]string{"host": host}
	for k, vs := range h {
		trimmed := make([]string, len(vs))
		for i, v := range vs {
			trimmed[i] = strings.Join(strings.Fields(v), " ")
		}
		values[strings.ToLower(k)] = strings.Join(trimmed, ",")
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte(':')
		b.WriteString(values[k])
		b.WriteByte('\n')
	}
	return strings.Join(keys, ";"), b.String()
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}
