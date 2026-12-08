package aliyunoss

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
	algorithm       = "OSS4-HMAC-SHA256"
	unsignedPayload = "UNSIGNED-PAYLOAD"
	dateTimeFormat  = "20060102T150405Z"
	dateFormat      = "20060102"
)

// signer 是 OSS V4 签名（OSS4-HMAC-SHA256）。算法与 aliyun/alibabacloud-oss-go-sdk-v2 的 oss/signer/v4.go 一致，
// 由 signer_test.go 里摘自它的 signer_test.go 的用例固定。
type signer struct {
	accessKeyID     string
	accessKeySecret string
	region          string
}

func (s signer) scope(t time.Time) string {
	return t.UTC().Format(dateFormat) + "/" + s.region + "/oss/aliyun_v4_request"
}

func (s signer) signingKey(t time.Time) []byte {
	k := hmacSHA256([]byte("aliyun_v4"+s.accessKeySecret), t.UTC().Format(dateFormat))
	k = hmacSHA256(k, s.region)
	k = hmacSHA256(k, "oss")
	return hmacSHA256(k, "aliyun_v4_request")
}

func (s signer) sign(t time.Time, stringToSign string) string {
	return hex.EncodeToString(hmacSHA256(s.signingKey(t), stringToSign))
}

// authorization 给一个请求签名：设置 x-oss-date、x-oss-content-sha256，返回 Authorization 头的值。bucket、key 是原始值
// （未编码），rawQuery 是已编码的查询串，additional 是额外参与签名的头名（为空时只签 x-oss-*、content-type、content-md5）。
func (s signer) authorization(method, bucket, key, rawQuery string, h http.Header, additional []string, t time.Time) string {
	h.Set("x-oss-date", t.UTC().Format(dateTimeFormat))
	h.Set("x-oss-content-sha256", unsignedPayload)
	extra := additionalHeaders(h, additional)
	canonical := strings.Join([]string{
		method,
		canonicalURI(bucket, key),
		canonicalQuery(rawQuery),
		canonicalHeaders(h, extra),
		strings.Join(extra, ";"),
		hashedPayload(h),
	}, "\n")
	sts := s.stringToSign(t, canonical)
	auth := algorithm + " Credential=" + s.accessKeyID + "/" + s.scope(t)
	if len(extra) > 0 {
		auth += ",AdditionalHeaders=" + strings.Join(extra, ";")
	}
	return auth + ",Signature=" + s.sign(t, sts)
}

func (s signer) stringToSign(t time.Time, canonicalRequest string) string {
	sum := sha256.Sum256([]byte(canonicalRequest))
	return algorithm + "\n" + t.UTC().Format(dateTimeFormat) + "\n" + s.scope(t) + "\n" + hex.EncodeToString(sum[:])
}

// postSignature 是 PostObject 的签名：待签字符串就是 Base64 编码后的 policy。
func (s signer) postSignature(t time.Time, base64Policy string) string {
	return s.sign(t, base64Policy)
}

func (s signer) credential(t time.Time) string { return s.accessKeyID + "/" + s.scope(t) }

func canonicalURI(bucket, key string) string {
	uri := "/"
	if bucket != "" {
		uri += bucket + "/"
	}
	return escapePath(uri + key)
}

// escapePath 保留 A-Z a-z 0-9 - . _ ~ 和 /，其余字节编码成大写 %XX。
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

// canonicalQuery 按编码后的参数名排序；值为空时只写参数名。
func canonicalQuery(raw string) string {
	if raw == "" {
		return ""
	}
	raw = strings.ReplaceAll(raw, "+", "%20")
	pairs := map[string]string{}
	var keys []string
	for p := range strings.SplitSeq(raw, "&") {
		if p == "" {
			continue
		}
		k, v, _ := strings.Cut(p, "=")
		if _, dup := pairs[k]; !dup {
			keys = append(keys, k)
		}
		pairs[k] = v
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		if pairs[k] == "" {
			parts[i] = k
		} else {
			parts[i] = k + "=" + pairs[k]
		}
	}
	return strings.Join(parts, "&")
}

func signedByDefault(name string) bool {
	return strings.HasPrefix(name, "x-oss-") || name == "content-type" || name == "content-md5"
}

func additionalHeaders(h http.Header, names []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.ToLower(n)
		if signedByDefault(n) || seen[n] || h.Get(n) == "" {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func canonicalHeaders(h http.Header, additional []string) string {
	extra := map[string]bool{}
	for _, n := range additional {
		extra[n] = true
	}
	values := map[string]string{}
	var names []string
	for k, vs := range h {
		n := strings.ToLower(k)
		if !signedByDefault(n) && !extra[n] {
			continue
		}
		trimmed := make([]string, len(vs))
		for i, v := range vs {
			trimmed[i] = strings.TrimSpace(v)
		}
		if _, dup := values[n]; !dup {
			names = append(names, n)
		}
		values[n] = strings.Join(trimmed, ",")
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(n)
		b.WriteByte(':')
		b.WriteString(values[n])
		b.WriteByte('\n')
	}
	return b.String()
}

func hashedPayload(h http.Header) string {
	if v := h.Get("x-oss-content-sha256"); v != "" {
		return v
	}
	return unsignedPayload
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}
