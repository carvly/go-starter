package ratelimit_test

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"

	"app.local/internal/kit/errs"
	"app.local/internal/platform/ratelimit"
	"app.local/internal/platform/redis"
	"app.local/internal/platform/tracing"
)

func discardLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

func TestRedisStore_SharesQuotaAcrossStoreInstances(t *testing.T) {
	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	limit := ratelimit.Limit{Rate: 2, Period: time.Minute, Burst: 2}
	// 两个 store 模拟两个实例：额度必须共享，而不是各自 2 次。
	a := ratelimit.New(client, "test", limit, discardLogger())
	b := ratelimit.New(client, "test", limit, discardLogger())
	for _, s := range []ratelimit.Limiter{a, b} {
		ratelimit.SetTimeout(s.(*ratelimit.RedisLimiter), time.Minute)
	}

	for i, s := range []ratelimit.Limiter{a, b} {
		if ok, _ := s.Allow(t.Context(), "1.2.3.4"); !ok {
			t.Fatalf("第 %d 次 Allow = false, want true", i+1)
		}
	}
	if ok, wait := a.Allow(t.Context(), "1.2.3.4"); ok || wait <= 0 {
		t.Errorf("第 3 次应该被限流并给出等待时间：ok=%v wait=%v", ok, wait)
	}
	if ok, _ := a.Allow(t.Context(), "5.6.7.8"); !ok {
		t.Error("不同标识符的额度应该相互独立")
	}
}

func TestRedisStore_FailsOpenWhenRedisDown(t *testing.T) {
	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	mr.Close()

	s := ratelimit.New(client, "test", ratelimit.Limit{Rate: 1, Period: time.Minute, Burst: 1}, discardLogger())
	if ok, _ := s.Allow(t.Context(), "1.2.3.4"); !ok {
		t.Error("Redis 不可用时应该放行")
	}
}

func TestNew_WithoutRedis_UsesMemory(t *testing.T) {
	s := ratelimit.New(nil, "test", ratelimit.Limit{Rate: 1, Period: time.Minute, Burst: 1}, discardLogger())
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ratelimit.SetClock(s.(*ratelimit.MemoryLimiter), func() time.Time { return now })
	if ok, _ := s.Allow(t.Context(), "x"); !ok {
		t.Fatal("第 1 次应该放行")
	}
	if ok, wait := s.Allow(t.Context(), "x"); ok || wait != time.Minute {
		t.Errorf("第 2 次应该被限流、等一分钟：ok=%v wait=%v", ok, wait)
	}
	now = now.Add(time.Minute)
	if ok, _ := s.Allow(t.Context(), "x"); !ok {
		t.Error("等够之后应该放行：被拒绝的那次不能占用额度")
	}
}

// 黑洞地址：接受连接但从不响应，模拟网络不通。限流必须很快放行，不能拖住请求。
func TestRedisStore_FailsOpenQuicklyWhenRedisHangs(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()
	client, err := redis.NewClient(ln.Addr().String(), "", tracing.Disabled())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	s := ratelimit.New(client, "test", ratelimit.Limit{Rate: 1, Period: time.Minute, Burst: 1}, discardLogger())
	start := time.Now()
	if ok, _ := s.Allow(t.Context(), "1.2.3.4"); !ok {
		t.Error("Redis 不响应时应该放行")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Redis 不响应时 Allow 耗时 %v，应该在限流查询超时后很快放行", elapsed)
	}
}

func TestPerSecond_FractionalRate(t *testing.T) {
	// 0.5 次/秒：第一次放行，紧接着的第二次拒绝，而不是全部拒绝。
	s := ratelimit.New(nil, "test", ratelimit.PerSecond(0.5), discardLogger())
	if ok, _ := s.Allow(t.Context(), "x"); !ok {
		t.Fatal("0.5 次/秒时第一次请求应该放行")
	}
	if ok, _ := s.Allow(t.Context(), "x"); ok {
		t.Error("紧接着的第二次请求应该被限流")
	}

	l := ratelimit.PerSecond(1.5)
	if got := float64(l.Rate) / l.Period.Seconds(); got != 1.5 || l.Burst != 3 {
		t.Errorf("PerSecond(1.5) = %+v（%v 次/秒），want 1.5 次/秒、burst 3", l, got)
	}
}

// 被限流的请求返回统一的 rate_limited（429），带还要等多久（渲染成 retry_after 和 Retry-After 头），客户端按它等待。
func TestMiddleware_RejectsWithRetryAfter(t *testing.T) {
	l := ratelimit.New(nil, "test", ratelimit.Limit{Rate: 1, Period: time.Minute, Burst: 1}, discardLogger())
	h := ratelimit.Middleware(l, ratelimit.Config{})(func(c *echo.Context) error { return c.NoContent(http.StatusNoContent) })
	do := func() error {
		return h(echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/", nil), httptest.NewRecorder()))
	}
	if err := do(); err != nil {
		t.Fatalf("第 1 次 = %v", err)
	}
	err := do()
	be, ok := errs.As(err)
	if !errors.Is(err, ratelimit.ErrRateLimited) || !ok || be.RetryAfter < time.Second {
		t.Errorf("被限流 = %v，want ErrRateLimited 且带至少 1 秒的 RetryAfter", err)
	}
}
