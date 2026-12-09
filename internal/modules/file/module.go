// Package file 是文件模块：客户端直传到对象存储，服务端检查后发布成不可变的正式对象，业务模块按 file_id 引用。
// module.go 是它对组合根暴露的唯一入口。
package file

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/labstack/echo/v5"
	echoMiddleware "github.com/labstack/echo/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	goredis "github.com/redis/go-redis/v9"
	"github.com/riverqueue/river"

	"app.local/internal/modules/file/adminapi"
	"app.local/internal/modules/file/domain"
	"app.local/internal/modules/file/httpapi"
	"app.local/internal/modules/file/jobs"
	"app.local/internal/modules/file/postgres"
	"app.local/internal/platform/dbtx"
	"app.local/internal/platform/httpclient"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/queue"
	"app.local/internal/platform/ratelimit"
)

// Deps 是 file 模块的全部依赖，由组合根注入。
type Deps struct {
	DB     *dbtx.Handle
	Config Config
	Queue  *queue.Inserter
	Logger *slog.Logger
	// Auth 是前台登录检查（user 的中间件）。
	Auth echo.MiddlewareFunc
	// Owners 用 user 的公开资料查询实现，每日清扫据此找出已注销的上传者。
	Owners domain.OwnerDirectory
	// Redis 为 nil 时限流退回进程内存。
	Redis *goredis.Client
	// PageOrigins 是带会话的页面（前台 CORS 允许的来源、后台），公开文件的域名不能与它们同站。
	PageOrigins []string
	// Metrics 是进程的 Registry，对象存储前提检查的结果注册进去；为 nil 时不输出。
	Metrics *prometheus.Registry
	// HTTPClientMetrics 是出站调用的指标，为 nil 时不记。
	HTTPClientMetrics *httpclient.Metrics
}

// Purpose 是业务模块的上传用途声明（组合根翻译后登记，见 AddPurposes）。
type Purpose = domain.Purpose

// OwnerUser 是前台用户上传者，OwnerStaff 是后台员工上传者。
const (
	OwnerUser  = domain.OwnerUser
	OwnerStaff = domain.OwnerStaff
)

type Module struct {
	Service     *domain.Service
	cfg         Config
	purposes    *domain.Purposes
	redis       *goredis.Client
	logger      *slog.Logger
	auth        echo.MiddlewareFunc
	pageOrigins []string
	// uploadOrigin 是浏览器直传的地址（scheme://host[:port]），没配服务商时为空。
	uploadOrigin string
	storageOK    prometheus.Gauge
	checkOnce    sync.Once
}

func New(d Deps) *Module {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	purposes := &domain.Purposes{}
	cfg := domain.DefaultConfig()
	cfg.Quota = domain.Quota{OwnerDailyUploads: d.Config.UserDailyUploads, OwnerDailyBytes: d.Config.UserDailyBytes, DailyBytesBudget: d.Config.DailyBytesBudget}
	deps := domain.Deps{
		Files:     postgres.NewRepository(d.DB),
		Counters:  postgres.NewCounterRepository(d.DB),
		Owners:    d.Owners,
		Publisher: publisher{q: d.Queue},
		UoW:       d.DB,
		Purposes:  purposes,
		Config:    cfg,
		Logger:    d.Logger,
	}
	uploadOrigin := ""
	if d.Config.StorageConfigured() {
		c := newClient(d.Config, d.HTTPClientMetrics)
		deps.Store = newStore(c, d.Config)
		uploadOrigin = postOrigin(c, d.Config)
	}
	m := &Module{
		Service: domain.NewService(deps), cfg: d.Config, purposes: purposes, redis: d.Redis, logger: d.Logger, auth: d.Auth,
		pageOrigins: d.PageOrigins, uploadOrigin: uploadOrigin,
		storageOK: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "file_storage_precondition_ok",
			Help: "对象存储的前提（Bucket 从未开启版本控制、复制时禁止覆盖生效）最近一次检查是否通过：1 通过，0 不通过或查询失败。",
		}),
	}
	if d.Metrics != nil {
		d.Metrics.MustRegister(m.storageOK)
	}
	return m
}

// AddPurposes 在组合根完成模块构造后登记 module 声明的上传用途，每个声明方独占一行；名字必须以 module 加下划线开头，
// 重复、类型不允许时 panic。
func (m *Module) AddPurposes(module string, ps ...Purpose) {
	m.purposes.Add(module, ps...)
}

// UserDataCleaner 是注销清理器，由组合根登记到 user：userM.AddDataCleaner(fileM.UserDataCleaner())。
func (m *Module) UserDataCleaner() *domain.Service { return m.Service }

// RegisterHTTP 挂载 api/openapi.yaml 中 tag=file 的全部操作。
func (m *Module) RegisterHTTP(g *echo.Group) {
	m.checkStartup()
	httpapi.Register(g, httpapi.NewHandler(m.Service), httpapi.Middlewares{
		Auth: m.auth,
		RateLimit: echoMiddleware.RateLimiterWithConfig(echoMiddleware.RateLimiterConfig{
			Store: ratelimit.NewStore(m.redis, "file", ratelimit.PerSecond(uploadRatePerSecond), m.logger),
		}),
	})
}

// RegisterAdminHTTP 挂载 api/admin.yaml 中 tag=file 的全部操作（员工上传，权限码 file:upload）。
func (m *Module) RegisterAdminHTTP(g *echo.Group) {
	m.checkStartup()
	adminapi.Register(g, adminapi.NewHandler(m.Service))
}

// AdminContentSources 是后台页面上传要直接访问的来源，由组合根加进后台的 CSP：浏览器直传私有 Bucket（connect-src），
// 显示公开文件（img-src）。没配服务商时为空。
func (m *Module) AdminContentSources() httpserver.ContentSources {
	var out httpserver.ContentSources
	if m.uploadOrigin != "" {
		out.Connect = []string{m.uploadOrigin}
	}
	if o := origin(m.cfg.PublicBaseURL); o != "" {
		out.Img = []string{o}
	}
	return out
}

// uploadRatePerSecond 是申请、确认上传按 IP 限流的默认值（全局限流之外的一道）。
const uploadRatePerSecond = 2

// RegisterJobs 注册 river worker。
func (m *Module) RegisterJobs(workers *queue.Workers) {
	m.checkStartup()
	queue.AddWorker(workers, jobs.NewCleanupWorker(m.Service))
	queue.AddWorker(workers, jobs.NewDeleteWorker(m.Service))
	queue.AddWorker(workers, jobs.NewPurgeWorker(m.Service))
	queue.AddWorker(workers, jobs.NewSweepWorker(m.Service, m.dailyCheck))
}

// PeriodicJobs：每小时清理（过期申请、过期行、删除对象的续批链），每日清扫已注销用户的文件并检查对象存储的前提；都在
// 进程启动时先跑一次。
func (m *Module) PeriodicJobs() []queue.Periodic {
	return []queue.Periodic{
		{Schedule: river.PeriodicInterval(time.Hour), Args: jobs.CleanupArgs{}, Opts: &river.PeriodicJobOpts{RunOnStart: true}},
		{Schedule: river.PeriodicInterval(24 * time.Hour), Args: jobs.SweepArgs{}, Opts: &river.PeriodicJobOpts{RunOnStart: true}},
	}
}

// checkStartup 是 api 和 worker 启动时的检查，失败就 panic（启动失败）：登记了公开用途时必须配了公开 Bucket 和域名，
// 公开域名不能与带会话的页面同站，已配置的 Bucket 必须从未开启过版本控制、服务商必须真的执行复制时的禁止覆盖（见
// domain.Service.CheckStorage；查询失败也不带着未知的前提运行）。没配服务商时只跳过，上传接口返回 503。
func (m *Module) checkStartup() {
	m.checkOnce.Do(func() {
		if !m.cfg.StorageConfigured() {
			return
		}
		if prefix, _, public := m.cfg.storage(); m.purposes.HasPublic() && public == "" {
			panic("file: public upload purposes are registered but " + prefix + "PUBLIC_BUCKET and FILE_PUBLIC_BASE_URL are not set")
		}
		if page, same := sameSite(m.cfg.PublicBaseURL, m.pageOrigins); same {
			panic(fmt.Sprintf("file: FILE_PUBLIC_BASE_URL %s is the same site as %s: user uploads must be served from a separate "+
				"site, or they can attack the session cookies", m.cfg.PublicBaseURL, page))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := m.Service.CheckStorage(ctx, m.cfg.publicBucket()); err != nil {
			panic(err.Error())
		}
		m.storageOK.Set(1)
	})
}

// dailyCheck 是每日的前提检查：只发现运维误改（记 error 日志、置指标），不改变其它进程的状态，也拦不住两次检查之间的
// 变更；云账号侧要限制能修改 Bucket 版本控制的人员和角色。
func (m *Module) dailyCheck(ctx context.Context) error {
	if !m.cfg.StorageConfigured() {
		return nil
	}
	if err := m.Service.CheckStorage(ctx, m.cfg.publicBucket()); err != nil {
		m.storageOK.Set(0)
		return err
	}
	m.storageOK.Set(1)
	return nil
}
