package miniapp_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"app.local/internal/platform/wechat/miniapp"
)

// stable_token 的请求不带 force_refresh；token 缓存到过期前 5 分钟，之后再取一次。
func TestAccessToken_CachesUntilNearExpiry(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		if r.URL.Path != "/cgi-bin/stable_token" || req["appid"] != "wxapp" || req["secret"] != "s" || req["force_refresh"] != nil {
			t.Errorf("请求 = %s %s", r.URL.Path, body)
		}
		n := calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-" + string(rune('0'+n)), "expires_in": 7200})
	}))
	defer srv.Close()
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	c, err := miniapp.New(miniapp.Config{AppID: "wxapp", Secret: "s", APIBase: srv.URL, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if tok, err := c.AccessToken(t.Context()); err != nil || tok != "tok-1" {
			t.Fatalf("缓存内：%q %v", tok, err)
		}
	}
	now = now.Add(7200*time.Second - 4*time.Minute)
	if tok, err := c.AccessToken(t.Context()); err != nil || tok != "tok-2" || calls.Load() != 2 {
		t.Fatalf("快过期时换新：%q %v %d", tok, err, calls.Load())
	}
}

func TestAccessToken_ErrCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"errcode":40013,"errmsg":"invalid appid"}`))
	}))
	defer srv.Close()
	c, err := miniapp.New(miniapp.Config{AppID: "wxapp", Secret: "s", APIBase: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.AccessToken(t.Context()); err == nil {
		t.Fatal("errcode 非 0 报错")
	}
}
