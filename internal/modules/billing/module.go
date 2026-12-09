// Package billing 是计费模块：商品目录、订单、档位与功能开关、额度账本（周期发放、按量扣减、欠额）。module.go 是
// 它对组合根暴露的唯一入口。
package billing

import (
	"log/slog"
	"time"

	"github.com/labstack/echo/v5"
	echoMiddleware "github.com/labstack/echo/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	goredis "github.com/redis/go-redis/v9"
	"github.com/riverqueue/river"

	"app.local/internal/modules/billing/adminapi"
	"app.local/internal/modules/billing/channel"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/httpapi"
	"app.local/internal/modules/billing/jobs"
	"app.local/internal/modules/billing/postgres"
	"app.local/internal/platform/dbtx"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/queue"
	"app.local/internal/platform/ratelimit"
)

// Deps 是 billing 模块的全部依赖，由组合根注入。
type Deps struct {
	DB     *dbtx.Handle
	Config Config
	Queue  *queue.Inserter
	Logger *slog.Logger
	// Metrics 是进程的 Registry，订阅对齐指标注册进去；为 nil 时不输出。
	Metrics *prometheus.Registry
	// Auth 是前台的登录检查。
	Auth echo.MiddlewareFunc
	// Users 判断用户是否仍然存在且没有注销，每日清扫用；由组合根用 user 模块适配。
	Users domain.UserDirectory
	// Channels 是支付渠道的运行期依赖（如微信 JSAPI 支付查 openid），由组合根用其它模块适配；渠道新增依赖只改 ChannelDeps。
	Channels ChannelDeps
	// Redis 是兑换码限流的计数存储，为 nil 时退回进程内存（多实例下额度是配置值 × 实例数）。
	Redis *goredis.Client
}

// ChannelDeps 是支付渠道的运行期依赖，见 channel.Deps。
type ChannelDeps = channel.Deps

// WeChatMini 是小程序的服务端能力，见 channel.WeChatMini。
type WeChatMini = channel.WeChatMini

type Module struct {
	Service   *domain.Service
	auth      echo.MiddlewareFunc
	redis     *goredis.Client
	logger    *slog.Logger
	listeners []EntitlementListener
}

func New(d Deps) *Module {
	loc, err := time.LoadLocation(d.Config.Timezone)
	if err != nil {
		panic("billing: BILLING_TIMEZONE passed LoadConfig but does not load: " + err.Error())
	}
	deps := postgres.Deps(d.DB)
	subscriptions := postgres.NewSubscriptionRepository(d.DB)
	deps.Subscriptions = subscriptions
	metrics, err := newSubscriptionMetrics(d.Metrics, subscriptions.SyncFailureCount)
	if err != nil {
		panic("billing: register metrics: " + err.Error())
	}
	deps.Metrics = metrics
	deps.Users, deps.Publisher, deps.Logger = d.Users, publisher{q: d.Queue}, d.Logger
	deps.Channels = channel.Registry(d.Config.channels, d.Channels)
	deps.Config = domain.Config{
		Location: loc, OrderTTL: d.Config.OrderTTL, DefaultChannels: d.Config.defaultChannels(), RedeemPlatforms: d.Config.RedeemPlatforms,
	}
	svc := domain.NewService(deps)
	return &Module{Service: svc, auth: d.Auth, redis: d.Redis, logger: d.Logger}
}

// RegisterHTTP 挂载 api/openapi.yaml 中 tag=billing 的全部操作。
func (m *Module) RegisterHTTP(g *echo.Group) {
	httpapi.Register(g, httpapi.NewHandler(m.Service), httpapi.Middlewares{
		Auth: m.auth,
		RedeemByIP: echoMiddleware.RateLimiterWithConfig(echoMiddleware.RateLimiterConfig{
			Store: ratelimit.NewStore(m.redis, "billing_redeem_ip", perMinute(redeemPerIPPerMinute), m.logger),
		}),
		RedeemByUser: m.perUser("billing_redeem_user", redeemPerUserPerMinute),
		CancelByUser: m.perUser("billing_cancel_user", cancelPerUserPerMinute),
	})
}

// perUser 是按登录用户计数的限流，name 区分各操作的计数（各自独立，互不占用额度）。
func (m *Module) perUser(name string, n int) echo.MiddlewareFunc {
	return echoMiddleware.RateLimiterWithConfig(echoMiddleware.RateLimiterConfig{
		Store: ratelimit.NewStore(m.redis, name, perMinute(n), m.logger),
		IdentifierExtractor: func(c *echo.Context) (string, error) {
			s, err := httpserver.UserSessionFrom(c)
			if err != nil {
				return "", err
			}
			return s.UserID, nil
		},
	})
}

// RegisterAdminHTTP 挂载 api/admin.yaml 中 tag=billing 的全部操作。
func (m *Module) RegisterAdminHTTP(g *echo.Group) {
	adminapi.Register(g, adminapi.NewHandler(m.Service))
}

// 兑换码的限流：码约 80 位熵，限流挡的是批量试码和撞库，正常用户一分钟内不会兑换几次。取消订单每次同步调用渠道（查单、
// 关单），限流挡的是反复点击打满渠道接口，正常用户一分钟内只会放弃几笔订单。
const (
	redeemPerUserPerMinute = 5
	redeemPerIPPerMinute   = 20
	cancelPerUserPerMinute = 20
)

func perMinute(n int) ratelimit.Limit {
	return ratelimit.Limit{Rate: n, Period: time.Minute, Burst: n}
}

// RegisterJobs 注册 river worker：用量扣减（入站事件）、权益变化的编排（逐个调用登记的监听方）、渠道通知的处理、查单、
// 退款、批次授予收回、定时任务。
func (m *Module) RegisterJobs(workers *queue.Workers) {
	queue.AddWorker(workers, jobs.NewUsageRecordedWorker(m.Service))
	queue.AddWorker(workers, jobs.NewGrantRequestedWorker(m.Service))
	queue.AddWorker(workers, jobs.NewEntitlementChangedWorker(m.listeners))
	queue.AddWorker(workers, jobs.NewChannelNotificationWorker(m.Service))
	queue.AddWorker(workers, jobs.NewOrderSyncWorker(m.Service))
	queue.AddWorker(workers, jobs.NewOrderSweepWorker(m.Service))
	queue.AddWorker(workers, jobs.NewRefundWorker(m.Service))
	queue.AddWorker(workers, jobs.NewAwardRevokeWorker(m.Service))
	queue.AddWorker(workers, jobs.NewRefundSweepWorker(m.Service))
	queue.AddWorker(workers, jobs.NewDeliverySweepWorker(m.Service))
	queue.AddWorker(workers, jobs.NewSubscriptionSyncWorker(m.Service))
	queue.AddWorker(workers, jobs.NewSubscriptionSweepWorker(m.Service))
	queue.AddWorker(workers, jobs.NewAllowanceWorker(m.Service))
	queue.AddWorker(workers, jobs.NewEntitlementSweepWorker(m.Service))
	queue.AddWorker(workers, jobs.NewCleanupWorker(m.Service))
}

// PeriodicJobs：每分钟处理过期订单，每 5 分钟对齐还没有结果的退款，每 10 分钟发放到期的周期额度，每分钟重新计算到期的权益快照，每天清理（已注销用户的
// 数据、处理完的渠道通知）。间隔可能长于发布周期的任务设 RunOnStart（见 docs/agents/queue.md 的"定时任务"）：按天的
// 清理，以及停机或频繁发布后要尽快补发周期的额度发放。
func (m *Module) PeriodicJobs() []queue.Periodic {
	return []queue.Periodic{
		{Schedule: river.PeriodicInterval(time.Minute), Args: jobs.OrderSweepArgs{}},
		{Schedule: river.PeriodicInterval(5 * time.Minute), Args: jobs.RefundSweepArgs{}},
		{Schedule: river.PeriodicInterval(5 * time.Minute), Args: jobs.DeliverySweepArgs{}},
		{Schedule: river.PeriodicInterval(10 * time.Minute), Args: jobs.SubscriptionSweepArgs{}},
		{Schedule: river.PeriodicInterval(10 * time.Minute), Args: jobs.AllowanceArgs{}, Opts: &river.PeriodicJobOpts{RunOnStart: true}},
		{Schedule: river.PeriodicInterval(time.Minute), Args: jobs.EntitlementSweepArgs{}},
		{Schedule: river.PeriodicInterval(24 * time.Hour), Args: jobs.CleanupArgs{}, Opts: &river.PeriodicJobOpts{RunOnStart: true}},
	}
}

// UserDataCleaner 是注销清理器，由组合根登记到 user：userM.AddDataCleaner(billingM.UserDataCleaner())。
func (m *Module) UserDataCleaner() *domain.Service { return m.Service }
