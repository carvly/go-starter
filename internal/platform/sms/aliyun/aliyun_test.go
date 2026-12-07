package aliyun

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// 官方文档"V3 版本请求体&签名机制"的固定参数示例，期望值原样照抄。
func TestSignV3_OfficialExample(t *testing.T) {
	got := signV3(signInput{
		method: "POST", host: "ecs.cn-shanghai.aliyuncs.com", action: "RunInstances", version: "2014-05-26",
		date: "2023-10-26T10:22:32Z", nonce: "3156853299f313e23d1673dc12e1703d",
		query:       url.Values{"ImageId": {"win2019_1809_x64_dtc_zh-cn_40G_alibase_20230811.vhd"}, "RegionId": {"cn-shanghai"}},
		accessKeyID: "YourAccessKeyId", accessKeySecret: "YourAccessKeySecret",
	})
	want := "ACS3-HMAC-SHA256 Credential=YourAccessKeyId," +
		"SignedHeaders=host;x-acs-action;x-acs-content-sha256;x-acs-date;x-acs-signature-nonce;x-acs-version," +
		"Signature=06563a9e1b43f5dfe96b81484da74bceab24a1d853912eee15083a6f0f3283c0"
	if got["Authorization"] != want {
		t.Fatalf("Authorization =\n%s\nwant\n%s", got["Authorization"], want)
	}
	if got["x-acs-content-sha256"] != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Errorf("x-acs-content-sha256 = %s", got["x-acs-content-sha256"])
	}
}

func TestPercentEncode(t *testing.T) {
	if got := percentEncode("a b*c~d/阿"); got != "a%20b%2Ac~d%2F%E9%98%BF" {
		t.Errorf("percentEncode = %s", got)
	}
}

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := New(Config{
		AccessKeyID: "ak", AccessKeySecret: "secret", SignName: "示例签名", TemplateCode: "SMS_1",
		BaseURL: srv.URL, Now: func() time.Time { return time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC) },
		Nonce: func() string { return "n1" },
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSendVerificationCode_RequestAndSuccess(t *testing.T) {
	var form url.Values
	var header http.Header
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		form, _ = url.ParseQuery(string(raw))
		header = r.Header.Clone()
		if r.Method != http.MethodPost || r.URL.Path != "/" || r.URL.RawQuery != "" {
			t.Errorf("request = %s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
		}
		_, _ = io.WriteString(w, `{"Code":"OK","Message":"OK","BizId":"b","RequestId":"r"}`)
	})
	if err := c.SendVerificationCode(t.Context(), "+8613800000001", "012345"); err != nil {
		t.Fatal(err)
	}
	if form.Get("PhoneNumbers") != "8613800000001" || form.Get("SignName") != "示例签名" || form.Get("TemplateCode") != "SMS_1" ||
		form.Get("TemplateParam") != `{"code":"012345"}` {
		t.Errorf("form = %v", form)
	}
	if header.Get("X-Acs-Action") != "SendSms" || header.Get("X-Acs-Version") != "2017-05-25" ||
		header.Get("X-Acs-Date") != "2026-12-07T08:00:00Z" || header.Get("X-Acs-Signature-Nonce") != "n1" {
		t.Errorf("x-acs headers = %v", header)
	}
	auth := header.Get("Authorization")
	if !strings.HasPrefix(auth, "ACS3-HMAC-SHA256 Credential=ak,SignedHeaders=content-type;host;x-acs-action;") {
		t.Errorf("Authorization = %s", auth)
	}
}

func TestSendVerificationCode_APIErrorHidesMessage(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"Code":"isv.BUSINESS_LIMIT_CONTROL","Message":"触发号码 13800000001 的分钟级流控","RequestId":"r2"}`)
	})
	err := c.SendVerificationCode(t.Context(), "+8613800000001", "012345")
	var apiErr *APIError
	if err == nil || !asAPIError(err, &apiErr) || apiErr.Code != "isv.BUSINESS_LIMIT_CONTROL" || apiErr.ErrorType() != "business_limit_control" {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(err.Error(), "13800000001") || strings.Contains(err.Error(), "012345") {
		t.Errorf("错误里不能带号码和验证码：%v", err)
	}
}

func TestConfigValidate(t *testing.T) {
	if _, err := New(Config{AccessKeyID: "ak", AccessKeySecret: "s", SignName: "x"}); err == nil {
		t.Error("缺模板时应报错")
	}
}

func asAPIError(err error, target **APIError) bool { return errors.As(err, target) }
