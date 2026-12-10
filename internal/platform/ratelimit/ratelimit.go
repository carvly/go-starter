// Package ratelimit 是 HTTP 限流：计数存储和 Echo 中间件。配置了 Redis 时用 GCRA（go-redis/redis_rate），所有实例共享
// 额度；没配时退回进程内存，多实例下实际额度是"配置值 × 实例数"。被限流的请求一律返回 429 rate_limited，带
// retry_after（多少秒后可以再试），客户端不用区分是哪一道限流。
package ratelimit

import (
	"context"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/go-redis/redis_rate/v10"
	"github.com/labstack/echo/v5"
	goredis "github.com/redis/go-redis/v9"
	"golang.org/x/time/rate"

	"app.local/internal/kit/errs"
)

// ErrRateLimited 是被限流：经 WithRetryAfter 带上还要等多久。
var ErrRateLimited = errs.New(errs.KindTooManyRequests, "rate_limited", "请求太频繁，请稍后再试")

// Limit 表示每 Period 允许 Rate 次请求，突发上限 Burst。
type Limit struct {
	Rate   int
	Period time.Duration
	Burst  int
}

// PerSecond 把"每秒 rate 次"（可以是小数，比如 0.5）换成整数的 Limit，突发上限为
// 两秒的额度、至少 1。直接 int(rate) 会把 0.5 截成 0，变成全部拒绝。
func PerSecond(rate float64) Limit {
	const scale = 1000
	return Limit{
		Rate:   max(1, int(math.Round(rate*scale))),
		Period: scale * time.Second,
		Burst:  max(1, int(math.Ceil(rate*2))),
	}
}

// Limiter 是一条限流规则的计数：Allow 消耗 key 的一次额度，额度不够时不消耗、返回 false 和还要等多久。
type Limiter interface {
	Allow(ctx context.Context, key string) (ok bool, retryAfter time.Duration)
}

// redisTimeout 是单次限流查询的上限。限流中间件排在请求超时之前，不设上限的话
// Redis 网络不通时每个请求都要等 go-redis 的拨号/读超时加重试，可能是好几秒。
const redisTimeout = 100 * time.Millisecond

// New 在 client 为 nil 时返回内存计数。name 区分不同限流规则的 key 空间。
func New(client *goredis.Client, name string, limit Limit, logger *slog.Logger) Limiter {
	if client == nil {
		return &MemoryLimiter{
			limit:   rate.Limit(float64(limit.Rate) / limit.Period.Seconds()),
			burst:   limit.Burst,
			idleTTL: max(5*time.Minute, 2*limit.Period),
			keys:    map[string]*memoryEntry{},
			now:     time.Now,
		}
	}
	return &RedisLimiter{
		limiter: redis_rate.NewLimiter(client),
		prefix:  "ratelimit:" + name + ":",
		limit:   redis_rate.Limit{Rate: limit.Rate, Period: limit.Period, Burst: limit.Burst},
		logger:  logger,
		timeout: redisTimeout,
	}
}

// RedisLimiter 在 Redis 故障时放行请求并记日志（fail open）：限流是保护措施，
// 不能因为它的存储不可用就让整个 API 不可用。
type RedisLimiter struct {
	limiter *redis_rate.Limiter
	prefix  string
	limit   redis_rate.Limit
	logger  *slog.Logger
	timeout time.Duration
}

func (s *RedisLimiter) Allow(ctx context.Context, key string) (bool, time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	res, err := s.limiter.Allow(ctx, s.prefix+key, s.limit)
	if err != nil {
		s.logger.WarnContext(ctx, "redis rate limiter failed, allowing request", slog.String("key", s.prefix+key), slog.Any("error", err))
		return true, 0
	}
	if res.Allowed > 0 {
		return true, 0
	}
	return false, res.RetryAfter
}

// MemoryLimiter 是进程内的令牌桶，每个 key 一个；超过 idleTTL 没有请求的 key 被清掉。
type MemoryLimiter struct {
	limit   rate.Limit
	burst   int
	idleTTL time.Duration
	now     func() time.Time

	mu        sync.Mutex
	keys      map[string]*memoryEntry
	lastSweep time.Time
}

type memoryEntry struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

func (m *MemoryLimiter) Allow(_ context.Context, key string) (bool, time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if now.Sub(m.lastSweep) > m.idleTTL {
		for k, e := range m.keys {
			if now.Sub(e.lastSeen) > m.idleTTL {
				delete(m.keys, k)
			}
		}
		m.lastSweep = now
	}
	e, ok := m.keys[key]
	if !ok {
		e = &memoryEntry{limiter: rate.NewLimiter(m.limit, m.burst)}
		m.keys[key] = e
	}
	e.lastSeen = now
	r := e.limiter.ReserveN(now, 1)
	if !r.OK() {
		return false, time.Second
	}
	if d := r.DelayFrom(now); d > 0 {
		r.CancelAt(now)
		return false, d
	}
	return true, 0
}

// Config 是限流中间件的配置。
type Config struct {
	// Skipper 返回 true 的请求不计数。
	Skipper func(c *echo.Context) bool
	// Identifier 取计数的 key；为 nil 时按客户端 IP（c.RealIP）。返回的错误原样交给错误处理。
	Identifier func(c *echo.Context) (string, error)
}

// Middleware 按 Limiter 限流；被限流时返回 ErrRateLimited 和还要等多久（至少 1 秒）。
func Middleware(l Limiter, cfg Config) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if cfg.Skipper != nil && cfg.Skipper(c) {
				return next(c)
			}
			key := c.RealIP()
			if cfg.Identifier != nil {
				var err error
				if key, err = cfg.Identifier(c); err != nil {
					return err
				}
			}
			if ok, wait := l.Allow(c.Request().Context(), key); !ok {
				return ErrRateLimited.WithRetryAfter(max(wait, time.Second))
			}
			return next(c)
		}
	}
}

var (
	_ Limiter = (*RedisLimiter)(nil)
	_ Limiter = (*MemoryLimiter)(nil)
)
