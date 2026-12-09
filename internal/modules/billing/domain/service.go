package domain

import (
	"context"
	"fmt"
	"log/slog"
	"time"
	"uuid"

	"app.local/internal/kit/uow"
)

// Service 是 billing 的全部业务规则：商品目录、订单、权益（档位、功能开关）与额度账本。
type Service struct {
	catalog       CatalogRepository
	meters        MeterRepository
	orders        OrderRepository
	refunds       RefundRepository
	issues        IssueRepository
	awards        AwardRepository
	trials        TrialRepository
	redeem        RedeemRepository
	promotions    PromotionRepository
	notifications ChannelNotificationRepository
	subscriptions SubscriptionRepository
	reclaims      ReclaimRepository
	entitlements  EntitlementRepository
	quota         QuotaRepository
	userData      UserDataStore
	users         UserDirectory
	publisher     Publisher
	channels      Channels
	uow           uow.UnitOfWork
	logger        *slog.Logger
	metrics       SubscriptionMetrics
	cfg           Config
	now           func() time.Time
	// defs 是业务登记的功能、额度、档位组、计量项和资格规则，启动时登记完，之后只读。
	defs definitions
}

func NewService(d Deps) *Service {
	s := &Service{
		catalog:       d.Catalog,
		meters:        d.Meters,
		orders:        d.Orders,
		refunds:       d.Refunds,
		issues:        d.Issues,
		awards:        d.Awards,
		trials:        d.Trials,
		redeem:        d.Redeem,
		promotions:    d.Promotions,
		notifications: d.Notifications,
		subscriptions: d.Subscriptions,
		reclaims:      d.Reclaims,
		entitlements:  d.Entitlements,
		quota:         d.Quota,
		userData:      d.UserData,
		users:         d.Users,
		publisher:     d.Publisher,
		channels:      d.Channels,
		uow:           d.UoW,
		logger:        d.Logger,
		metrics:       d.Metrics,
		cfg:           d.Config,
		defs:          newDefinitions(),
	}
	now := d.Now
	if now == nil {
		now = time.Now
	}
	// Postgres 的时间精度是微秒：先截断，写进库再读回来的时刻和内存里的相等。
	s.now = func() time.Time { return now().Truncate(time.Microsecond) }
	return s
}

func (s *Service) log() *slog.Logger {
	if s.logger != nil {
		return s.logger
	}
	return slog.Default()
}

func newID() string { return uuid.NewV7().String() }

const (
	DefaultListLimit = 20
	MaxListLimit     = 100
)

func normalizeLimit(limit int) int {
	if limit <= 0 || limit > MaxListLimit {
		return DefaultListLimit
	}
	return limit
}

// dueBatch 是定时任务一次处理的条数：每次执行都要在 river 的任务超时内做完，处理不完的留给下一次。到期记录按到期时间排序，
// 一直失败的记录一直排在最前面，积到 dueBatch 条以上时正常记录永远轮不到，所以 sweep 每轮都报告失败条数。
const dueBatch = 500

// sweep 是定时任务处理一批到期记录的统一做法：逐条调用 fn（fn 自己开事务，失败时记一条带记录标识的错误日志），单条失败
// 跳过，不挡住后面的。有失败时返回一条只带失败条数的错误，由队列记录：每条失败的详情只记一次，每轮的失败条数记一次，
// 持续出现就要人工处理。返回成功处理的条数。
func sweep[T any](ctx context.Context, items []T, fn func(context.Context, T) error) (int, error) {
	failed := 0
	for _, it := range items {
		if err := fn(ctx, it); err != nil {
			failed++
		}
	}
	if failed > 0 {
		return len(items) - failed, fmt.Errorf("billing: %d of %d due records failed, see the error log of each", failed, len(items))
	}
	return len(items), nil
}
