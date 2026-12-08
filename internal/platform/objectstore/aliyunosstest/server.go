// Package aliyunosstest 是阿里云 OSS 的假服务器，只能在测试里导入：按真实规则独立重算 V4 签名、校验 PostObject 的
// policy，实现 HeadObject、带 If-Match 的 Range GetObject、带源 ETag 条件和禁止覆盖的 CopyObject、DeleteObject、
// GetBucketVersioning（版本控制状态可设置）。签名校验是独立实现，与 aliyunoss 的签名互相印证；两者的基准是 aliyunoss
// 里摘自 SDK 的用例。
package aliyunosstest

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"app.local/internal/platform/httpclient"
)

// Endpoint 是假服务器扮演的 OSS 域名；客户端用 PlainHTTP 和 Transport() 连到它。
const Endpoint = "oss-test.local"

// Object 是假服务器里的一个对象。
type Object struct {
	Data         []byte
	ContentType  string
	CacheControl string
	ETag         string
}

// Server 是假的 OSS。
type Server struct {
	*httptest.Server
	AccessKeyID     string
	AccessKeySecret string
	Region          string
	// Now 是服务器时钟，为 nil 时用 time.Now；签名时间与它相差超过 15 分钟的请求被拒绝。
	Now func() time.Time

	mu         sync.Mutex
	objects    map[string]map[string]Object
	versioning map[string]string
	// PostForbidOverwrite 记录最近一次表单直传是否带了 x-oss-forbid-overwrite=true。
	PostForbidOverwrite bool
}

// New 启动假服务器，测试结束时关闭。
func New(t testing.TB, accessKeyID, secret, region string) *Server {
	s := &Server{AccessKeyID: accessKeyID, AccessKeySecret: secret, Region: region,
		objects: map[string]map[string]Object{}, versioning: map[string]string{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// Transport 把任何 <bucket>.Endpoint 的请求都连到假服务器，Host 头保持原样（服务器据此区分 Bucket）。
func (s *Server) Transport() http.RoundTripper {
	addr := s.Listener.Addr().String()
	return &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
}

// Put 直接放一个对象（模拟上一次直传，或测试里替换内容）。
func (s *Server) Put(bucket, key, contentType string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.put(bucket, key, Object{Data: append([]byte(nil), data...), ContentType: contentType})
}

func (s *Server) put(bucket, key string, o Object) {
	sum := md5.Sum(o.Data)
	o.ETag = `"` + strings.ToUpper(hex.EncodeToString(sum[:])) + `"`
	if s.objects[bucket] == nil {
		s.objects[bucket] = map[string]Object{}
	}
	s.objects[bucket][key] = o
}

// Object 返回对象，不存在时 ok 为 false。
func (s *Server) Object(bucket, key string) (Object, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.objects[bucket][key]
	return o, ok
}

// SetVersioning 设置 Bucket 的版本控制状态："" 是从未开启，Enabled、Suspended。开启或暂停后禁止覆盖失效。
func (s *Server) SetVersioning(bucket, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.versioning[bucket] = status
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	bucket, _, _ := strings.Cut(r.Host, ".")
	if r.Method == http.MethodPost {
		s.postObject(w, r, bucket)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/")
	if code, msg := s.verifyHeaderAuth(r, bucket, key); code != "" {
		writeError(w, r, http.StatusForbidden, code, msg)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && key == "" && r.URL.RawQuery == "versioning":
		w.Header().Set("Content-Type", "application/xml")
		if v := s.versioning[bucket]; v != "" {
			_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><VersioningConfiguration><Status>%s</Status></VersioningConfiguration>`, v)
		} else {
			_, _ = io.WriteString(w, `<VersioningConfiguration xmlns="http://doc.oss-cn-hangzhou.aliyuncs.com"/>`)
		}
	case r.Method == http.MethodHead:
		o, ok := s.objects[bucket][key]
		if !ok {
			writeError(w, r, http.StatusNotFound, "NoSuchKey", "The specified key does not exist.")
			return
		}
		writeObjectHeaders(w, o)
	case r.Method == http.MethodGet:
		s.getObject(w, r, bucket, key)
	case r.Method == http.MethodPut && r.Header.Get("x-oss-copy-source") != "":
		s.copyObject(w, r, bucket, key)
	case r.Method == http.MethodPut:
		data, err := io.ReadAll(r.Body)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, "InvalidArgument", err.Error())
			return
		}
		s.put(bucket, key, Object{Data: data, ContentType: r.Header.Get("Content-Type")})
		w.Header().Set("ETag", s.objects[bucket][key].ETag)
	case r.Method == http.MethodDelete:
		delete(s.objects[bucket], key)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed", "not supported by the fake")
	}
}

func writeObjectHeaders(w http.ResponseWriter, o Object) {
	w.Header().Set("ETag", o.ETag)
	w.Header().Set("Content-Type", o.ContentType)
	if o.CacheControl != "" {
		w.Header().Set("Cache-Control", o.CacheControl)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(o.Data)))
}

func (s *Server) getObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	o, ok := s.objects[bucket][key]
	if !ok {
		writeError(w, r, http.StatusNotFound, "NoSuchKey", "The specified key does not exist.")
		return
	}
	if m := r.Header.Get("If-Match"); m != "" && m != o.ETag {
		writeError(w, r, http.StatusPreconditionFailed, "PreconditionFailed", "At least one of the pre-conditions you specified did not hold.")
		return
	}
	data := o.Data
	status := http.StatusOK
	if rg := r.Header.Get("Range"); rg != "" {
		var from, to int
		if _, err := fmt.Sscanf(rg, "bytes=%d-%d", &from, &to); err != nil || from > to {
			writeError(w, r, http.StatusBadRequest, "InvalidArgument", "bad range")
			return
		}
		if from >= len(data) {
			writeError(w, r, http.StatusRequestedRangeNotSatisfiable, "InvalidRange", "The requested range cannot be satisfied.")
			return
		}
		data = data[from:min(to+1, len(data))]
		status = http.StatusPartialContent
	}
	w.Header().Set("ETag", o.ETag)
	w.Header().Set("Content-Type", o.ContentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func (s *Server) copyObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	srcBucket, srcKey, ok := strings.Cut(strings.TrimPrefix(r.Header.Get("x-oss-copy-source"), "/"), "/")
	if !ok {
		writeError(w, r, http.StatusBadRequest, "InvalidArgument", "bad x-oss-copy-source")
		return
	}
	if k, err := url.PathUnescape(srcKey); err == nil {
		srcKey = k
	}
	src, ok := s.objects[srcBucket][srcKey]
	if !ok {
		writeError(w, r, http.StatusNotFound, "NoSuchKey", "The specified key does not exist.")
		return
	}
	if m := r.Header.Get("x-oss-copy-source-if-match"); m != "" && m != src.ETag {
		writeError(w, r, http.StatusPreconditionFailed, "PreconditionFailed", "At least one of the pre-conditions you specified did not hold.")
		return
	}
	if _, exists := s.objects[bucket][key]; exists && r.Header.Get("x-oss-forbid-overwrite") == "true" && s.versioning[bucket] == "" {
		writeError(w, r, http.StatusConflict, "FileAlreadyExists", "The object you specified already exists and can not be overwritten.")
		return
	}
	dst := Object{Data: src.Data, ContentType: src.ContentType, CacheControl: src.CacheControl}
	if r.Header.Get("x-oss-metadata-directive") == "REPLACE" {
		dst.ContentType, dst.CacheControl = r.Header.Get("Content-Type"), r.Header.Get("Cache-Control")
	}
	s.put(bucket, key, dst)
	w.Header().Set("Content-Type", "application/xml")
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><CopyObjectResult><ETag>%s</ETag><LastModified>%s</LastModified></CopyObjectResult>`,
		s.objects[bucket][key].ETag, s.now().UTC().Format("2006-01-02T15:04:05.000Z"))
}

// postObject 是表单直传：校验签名和 policy，file 必须是最后一个表单域。
func (s *Server) postObject(w http.ResponseWriter, r *http.Request, bucket string) {
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "InvalidArgument", "not multipart")
		return
	}
	fields := map[string]string{}
	var data []byte
	var fileType string
	seenFile := false
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeError(w, r, http.StatusBadRequest, "InvalidArgument", err.Error())
			return
		}
		if seenFile {
			writeError(w, r, http.StatusBadRequest, "InvalidArgument", "file must be the last form field")
			return
		}
		v, _ := io.ReadAll(p)
		if p.FormName() == "file" {
			seenFile, data, fileType = true, v, p.Header.Get("Content-Type")
			continue
		}
		fields[strings.ToLower(p.FormName())] = string(v)
	}
	if !seenFile {
		writeError(w, r, http.StatusBadRequest, "IncorrectNumberOfFilesInPOSTRequest", "POST requires exactly one file upload per request.")
		return
	}
	if code, msg := s.checkPolicy(bucket, fields, int64(len(data))); code != "" {
		writeError(w, r, http.StatusForbidden, code, msg)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	forbid := fields["x-oss-forbid-overwrite"] == "true"
	s.PostForbidOverwrite = forbid
	if _, exists := s.objects[bucket][fields["key"]]; exists && forbid && s.versioning[bucket] == "" {
		writeError(w, r, http.StatusConflict, "FileAlreadyExists", "The object you specified already exists and can not be overwritten.")
		return
	}
	ct := fileType
	if v := fields["x-oss-content-type"]; v != "" {
		ct = v
	}
	s.put(bucket, fields["key"], Object{Data: data, ContentType: ct})
	status, _ := strconv.Atoi(fields["success_action_status"])
	if status != http.StatusOK && status != http.StatusCreated {
		status = http.StatusNoContent
	}
	w.WriteHeader(status)
}

func (s *Server) checkPolicy(bucket string, fields map[string]string, size int64) (string, string) {
	if fields["x-oss-signature-version"] != "OSS4-HMAC-SHA256" {
		return "AccessDenied", "x-oss-signature-version must be OSS4-HMAC-SHA256"
	}
	date, err := time.Parse("20060102T150405Z", fields["x-oss-date"])
	if err != nil {
		return "AccessDenied", "bad x-oss-date"
	}
	if fields["x-oss-credential"] != s.AccessKeyID+"/"+date.Format("20060102")+"/"+s.Region+"/oss/aliyun_v4_request" {
		return "InvalidAccessKeyId", "bad x-oss-credential"
	}
	if want := s.signature(date, fields["policy"]); !hmac.Equal([]byte(want), []byte(fields["x-oss-signature"])) {
		return "SignatureDoesNotMatch", "The request signature we calculated does not match the signature you provided."
	}
	raw, err := base64.StdEncoding.DecodeString(fields["policy"])
	if err != nil {
		return "InvalidPolicyDocument", "policy is not base64"
	}
	var policy struct {
		Expiration string `json:"expiration"`
		Conditions []json.RawMessage
	}
	if err := json.Unmarshal(raw, &policy); err != nil {
		return "InvalidPolicyDocument", "policy is not json"
	}
	exp, err := time.Parse(time.RFC3339, policy.Expiration)
	if err != nil || !s.now().Before(exp) {
		return "AccessDenied", "Invalid according to Policy: Policy expired."
	}
	required := map[string]bool{"x-oss-signature-version": false, "x-oss-credential": false, "x-oss-date": false}
	for _, c := range policy.Conditions {
		var obj map[string]string
		if json.Unmarshal(c, &obj) == nil {
			for k, v := range obj {
				got := fields[strings.ToLower(k)]
				if k == "bucket" {
					got = bucket
				}
				if got != v {
					return "AccessDenied", "Invalid according to Policy: Policy Condition failed: " + k
				}
				if _, ok := required[k]; ok {
					required[k] = true
				}
			}
			continue
		}
		var arr []any
		if err := json.Unmarshal(c, &arr); err != nil || len(arr) != 3 {
			return "InvalidPolicyDocument", "bad condition"
		}
		switch arr[0] {
		case "eq":
			name, _ := arr[1].(string)
			if fields[strings.TrimPrefix(name, "$")] != fmt.Sprint(arr[2]) {
				return "AccessDenied", "Invalid according to Policy: Policy Condition failed: " + name
			}
		case "content-length-range":
			lo, _ := arr[1].(float64)
			hi, _ := arr[2].(float64)
			if size < int64(lo) || size > int64(hi) {
				return "EntityTooLarge", "Your proposed upload exceeds the maximum allowed size."
			}
		default:
			return "InvalidPolicyDocument", fmt.Sprintf("condition %v not supported by the fake", arr[0])
		}
	}
	for k, ok := range required {
		if !ok {
			return "InvalidPolicyDocument", "policy must contain " + k
		}
	}
	return "", ""
}

// verifyHeaderAuth 独立重算 Authorization 头里的 V4 签名。
func (s *Server) verifyHeaderAuth(r *http.Request, bucket, key string) (string, string) {
	auth := r.Header.Get("Authorization")
	const prefix = "OSS4-HMAC-SHA256 Credential="
	if !strings.HasPrefix(auth, prefix) {
		return "AccessDenied", "missing V4 authorization"
	}
	parts := strings.Split(strings.TrimPrefix(auth, prefix), ",")
	cred, sig := parts[0], ""
	var additional []string
	for _, p := range parts[1:] {
		switch {
		case strings.HasPrefix(p, "Signature="):
			sig = strings.TrimPrefix(p, "Signature=")
		case strings.HasPrefix(p, "AdditionalHeaders="):
			additional = strings.Split(strings.TrimPrefix(p, "AdditionalHeaders="), ";")
		}
	}
	date, err := time.Parse("20060102T150405Z", r.Header.Get("x-oss-date"))
	if err != nil {
		return "AccessDenied", "bad x-oss-date"
	}
	if d := s.now().Sub(date); d > 15*time.Minute || d < -15*time.Minute {
		return "RequestTimeTooSkewed", "The difference between the request time and the current time is too large."
	}
	if cred != s.AccessKeyID+"/"+date.Format("20060102")+"/"+s.Region+"/oss/aliyun_v4_request" {
		return "InvalidAccessKeyId", "bad credential"
	}
	extra := map[string]bool{}
	for _, a := range additional {
		extra[a] = true
	}
	var names []string
	values := map[string]string{}
	for k, vs := range r.Header {
		n := strings.ToLower(k)
		if strings.HasPrefix(n, "x-oss-") || n == "content-type" || n == "content-md5" || extra[n] {
			names = append(names, n)
			values[n] = strings.TrimSpace(strings.Join(vs, ","))
		}
	}
	sort.Strings(names)
	var headers strings.Builder
	for _, n := range names {
		headers.WriteString(n)
		headers.WriteByte(':')
		headers.WriteString(values[n])
		headers.WriteByte('\n')
	}
	canonical := strings.Join([]string{r.Method, "/" + bucket + "/" + escape(key), r.URL.RawQuery, headers.String(),
		strings.Join(additional, ";"), r.Header.Get("x-oss-content-sha256")}, "\n")
	sum := sha256.Sum256([]byte(canonical))
	sts := "OSS4-HMAC-SHA256\n" + r.Header.Get("x-oss-date") + "\n" + date.Format("20060102") + "/" + s.Region +
		"/oss/aliyun_v4_request\n" + hex.EncodeToString(sum[:])
	if want := s.signature(date, sts); !hmac.Equal([]byte(want), []byte(sig)) {
		return "SignatureDoesNotMatch", "The request signature we calculated does not match the signature you provided."
	}
	return "", ""
}

func escape(key string) string {
	var b strings.Builder
	for _, c := range []byte(key) {
		if c == '/' || c == '-' || c == '.' || c == '_' || c == '~' || ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func (s *Server) signature(date time.Time, stringToSign string) string {
	mac := func(key []byte, data string) []byte {
		m := hmac.New(sha256.New, key)
		m.Write([]byte(data))
		return m.Sum(nil)
	}
	k := mac([]byte("aliyun_v4"+s.AccessKeySecret), date.Format("20060102"))
	k = mac(k, s.Region)
	k = mac(k, "oss")
	k = mac(k, "aliyun_v4_request")
	return hex.EncodeToString(mac(k, stringToSign))
}

func writeError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message><RequestId>fake-request</RequestId></Error>`,
		xmlEscape(code), xmlEscape(msg))
	w.Header().Set("x-oss-request-id", "fake-request")
	if r.Method == http.MethodHead {
		w.Header().Set("x-oss-err", base64.StdEncoding.EncodeToString([]byte(body)))
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// Upload 模拟客户端的表单直传：fields 按给定顺序之外的任意顺序放进表单，文件放在最后一个字段 file。返回 HTTP 状态码。
func (s *Server) Upload(ctx context.Context, postURL string, fields map[string]string, partContentType string, data []byte) (int, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := mw.WriteField(k, fields[k]); err != nil {
			return 0, err
		}
	}
	h := make(map[string][]string)
	h["Content-Disposition"] = []string{`form-data; name="file"; filename="upload"`}
	h["Content-Type"] = []string{partContentType}
	pw, err := mw.CreatePart(h)
	if err != nil {
		return 0, err
	}
	if _, err := pw.Write(data); err != nil {
		return 0, err
	}
	if err := mw.Close(); err != nil {
		return 0, err
	}
	hc, err := httpclient.New(httpclient.Config{Service: "aliyun_oss_upload", BaseURL: postURL, Transport: s.Transport()})
	if err != nil {
		return 0, err
	}
	status := 0
	err = hc.Do(ctx, httpclient.Request{
		Method: http.MethodPost, Op: "PostObject", Path: "/",
		Header: http.Header{"Content-Type": {mw.FormDataContentType()}}, Body: body.Bytes(),
	}, func(r *httpclient.Response) error {
		status = r.Status
		return nil
	})
	return status, err
}
