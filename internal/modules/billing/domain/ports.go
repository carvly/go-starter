package domain

import (
	"context"
	"log/slog"
	"time"

	"app.local/internal/kit/page"
	"app.local/internal/kit/uow"
	"app.local/internal/modules/billing/events"
)

// ProductFilter 是后台商品列表的筛选条件，空值表示不限。
type ProductFilter struct {
	Keyword string
	Kind    []ProductKind
	Status  []ProductStatus
}

// ProductSortFields 是后台商品列表允许排序的字段。
var ProductSortFields = []string{"created_at", "code"}

// CatalogRepository 管 products、product_listings、listing_prices。
type CatalogRepository interface {
	// CreateProduct 时编码已被使用返回 ErrProductCodeTaken。
	CreateProduct(ctx context.Context, v *Product) error
	// UpdateProduct 是乐观锁更新：v.Version 是读到的版本，成功后加 1；不存在返回 ErrProductNotFound，
	// 版本不是最新返回 ErrProductConflict。
	UpdateProduct(ctx context.Context, v *Product) error
	GetProduct(ctx context.Context, id string) (*Product, error)
	// ProductsByIDs 里不存在的 ID 不出现在结果中。
	ProductsByIDs(ctx context.Context, ids []string) ([]*Product, error)
	ListProducts(ctx context.Context, f ProductFilter, s page.Sort, p page.Request) (page.Result[*Product], error)

	// CreateListing 时同一 (渠道, 渠道应用, 渠道商品标识) 已有上架项返回 ErrListingTaken。价格随上架项一起写入。
	CreateListing(ctx context.Context, v *Listing) error
	// UpdateListing 是乐观锁更新，价格整体替换；错误同 UpdateProduct（ErrListingNotFound、ErrListingConflict）。
	UpdateListing(ctx context.Context, v *Listing) error
	GetListing(ctx context.Context, id string) (*Listing, error)
	// ListingsByProduct 按 sort、创建时间排序。
	ListingsByProduct(ctx context.Context, productID string) ([]*Listing, error)
	// ActiveListings 是全部 active 的上架项（商品列表据此按端过滤），按 sort、创建时间排序。
	ActiveListings(ctx context.Context) ([]*Listing, error)
}

// MeterRepository 管 meters、meter_rates。
type MeterRepository interface {
	// CreateMeter 时编码已被使用返回 ErrMeterCodeTaken。
	CreateMeter(ctx context.Context, v *Meter) error
	// UpdateMeter 只改名称、单位；不存在返回 ErrMeterNotFound。
	UpdateMeter(ctx context.Context, v *Meter) error
	GetMeter(ctx context.Context, code string) (*Meter, error)
	ListMeters(ctx context.Context) ([]*Meter, error)
	CreateRate(ctx context.Context, v *Rate) error
	// Rates 是计量项的全部费率版本，按生效时间倒序。
	Rates(ctx context.Context, meterCode string) ([]*Rate, error)
}

// OrderRepository 管 orders。
type OrderRepository interface {
	// Create 时同一用户的 Idempotency-Key 已被使用返回 ErrIdempotencyKeyTaken（调用方读出已有订单比较参数）。
	Create(ctx context.Context, v *Order) error
	Get(ctx context.Context, id string) (*Order, error)
	// GetByIdempotencyKey 不存在返回 ErrOrderNotFound。
	GetByIdempotencyKey(ctx context.Context, userID, key string) (*Order, error)
	// SetClientPayload 保存调起参数和它的有效期，只对 pending 订单生效（其它状态什么也不做）；订单不存在返回 ErrOrderNotFound。
	SetClientPayload(ctx context.Context, id string, payload map[string]any, expiresAt time.Time) error
	// Lock 读出订单并加行锁，必须在事务里调用。
	Lock(ctx context.Context, id string) (*Order, error)
	// MarkPaid 把 pending 或 closed 订单改为 paid；已经是 paid 时什么也不做（不检查交易号）；渠道交易号已入账到别的订单
	// 返回 ErrChannelTxnTaken。
	MarkPaid(ctx context.Context, id, channelTxnID string, paidAt time.Time) error
	// MarkClosed 把 pending 订单改为 closed，订单已不是 pending 时返回 false。
	MarkClosed(ctx context.Context, id string, closedAt time.Time) (bool, error)
	// DueOrders 是 ExpiresAt 已到的 pending 订单，按 ExpiresAt 排序，最多 limit 条。
	DueOrders(ctx context.Context, now time.Time, limit int) ([]*Order, error)
	// HasPaid 报告用户有没有这个商品的已付订单（买断商品不能重复买）。接入退款时要排除全额退款的订单，否则退款后再也买不了。
	HasPaid(ctx context.Context, userID, productID string) (bool, error)
	// PageByUser 按 created_at、id 倒序分页；cursor 非法返回 ErrInvalidCursor。
	PageByUser(ctx context.Context, userID, cursor string, limit int) (items []*Order, nextCursor string, err error)
}

// ChannelNotificationRepository 管 channel_notifications（渠道通知收件箱）。
type ChannelNotificationRepository interface {
	// InsertNotification 时同一 (渠道, NotificationID) 已入库返回 false，不报错：渠道重发的通知只处理一次。
	InsertNotification(ctx context.Context, v *ChannelNotification) (bool, error)
	// LockNotification 读出通知并加行锁，必须在事务里调用；不存在返回 ErrChannelNotificationNotFound。
	LockNotification(ctx context.Context, id string) (*ChannelNotification, error)
	// FinishNotification 把通知改为 done 或 failed，记下原因和处理时刻。
	FinishNotification(ctx context.Context, id string, status NotificationStatus, reason string, at time.Time) error
	// PurgeNotifications 删除 before 之前处理完（done）的通知，最多 limit 条，返回删除的条数。
	PurgeNotifications(ctx context.Context, before time.Time, limit int) (int, error)
}

// EntitlementRepository 管 entitlement_segments、entitlement_states。
type EntitlementRepository interface {
	InsertSegment(ctx context.Context, v *Segment) error
	// Segments 是用户在某个档位组或功能开关上的全部时段。
	Segments(ctx context.Context, userID, typ, name string) ([]*Segment, error)
	// LockState 读出快照并加行锁，没有时先建一行（级别 0、版本 0）。必须在事务里调用：同一用户同一权益的重新计算排队执行。
	LockState(ctx context.Context, userID, typ, name string) (*EntitlementState, error)
	// SaveState 保存 LockState 读出的快照；快照不存在时报错。
	SaveState(ctx context.Context, v *EntitlementState) error
	// States 是用户的全部快照。
	States(ctx context.Context, userID string) ([]*EntitlementState, error)
	// DueStates 是 ValidUntil 已到、需要重新计算的快照，最多 limit 条。
	DueStates(ctx context.Context, now time.Time, limit int) ([]*EntitlementState, error)
}

// QuotaRepository 管 quota_allowances、quota_buckets、quota_usages、quota_allocations、quota_debts。
type QuotaRepository interface {
	// LockAccount 在事务里锁住 (用户, 额度 key)：同一个账户的扣减、入账、欠额抵扣串行执行。
	LockAccount(ctx context.Context, userID, key string) error

	CreateAllowance(ctx context.Context, v *Allowance) error
	// LockAllowance 读出发放计划并加行锁，不存在返回 ErrAllowanceNotFound。
	LockAllowance(ctx context.Context, id string) (*Allowance, error)
	// SaveAllowance 保存发放进度、结束时间、暂停状态。
	SaveAllowance(ctx context.Context, v *Allowance) error
	// DueAllowances 是有周期到期要发的计划 ID，最多 limit 个。
	DueAllowances(ctx context.Context, now time.Time, limit int) ([]string, error)

	// InsertBucket 时同一计划同一周期已发过返回 false，不报错。
	InsertBucket(ctx context.Context, v *Bucket) (bool, error)
	// UsableBuckets 是发生在 at 的用量能扣的桶（见 Bucket.usableAt），加行锁；必须在事务里调用，调用方已经 LockAccount。
	UsableBuckets(ctx context.Context, userID, key string, at time.Time) ([]*Bucket, error)
	SetBucketRemaining(ctx context.Context, id string, remaining int64) error
	// Buckets 是用户在 now 还可能有余额的桶（未回收、未到期、剩余大于 0），全部 key。
	Buckets(ctx context.Context, userID string, now time.Time) ([]*Bucket, error)

	// InsertUsage 时 UsageID 已存在返回 false，不报错：重复投递只扣一次。
	InsertUsage(ctx context.Context, v *Usage) (bool, error)
	InsertAllocations(ctx context.Context, v []Allocation) error
	// InsertDebt 时这笔用量已经有欠额返回错误：一笔用量只有一条欠额。
	InsertDebt(ctx context.Context, v *Debt) error
	// OpenDebts 是还没抵扣完的欠额，按产生的先后排序，加行锁；必须在事务里调用。
	OpenDebts(ctx context.Context, userID, key string) ([]*Debt, error)
	SetDebtRemaining(ctx context.Context, usageID string, remaining int64) error
	// DebtTotals 是用户每个 key 未抵扣的欠额合计，没有欠额的 key 不出现。
	DebtTotals(ctx context.Context, userID string) (map[string]int64, error)
	// PageUsages 按 created_at、usage_id 倒序分页；cursor 非法返回 ErrInvalidCursor。
	PageUsages(ctx context.Context, userID, cursor string, limit int) (items []*Usage, nextCursor string, err error)
}

// UserDataStore 是 billing 里按用户存的、注销时要删除的数据：档位与功能时段、权益快照、发放计划、额度桶、欠额。
// 订单和用量记录是财务记录，只存 user_id，注销后保留。
type UserDataStore interface {
	DeleteUserData(ctx context.Context, userID string) error
	// UserIDsAfter 按 user_id 升序返回有这类数据的用户，供每日清扫分批遍历。
	UserIDsAfter(ctx context.Context, afterUserID string, limit int) ([]string, error)
}

// UserDirectory 由组合根用 user 模块适配：ids 里仍然存在且没有注销的用户。
type UserDirectory interface {
	LiveUsers(ctx context.Context, ids []string) (map[string]bool, error)
}

// Publisher 发布 billing 的事件、入队 billing 自己的任务，必须在写入相关数据的同一个事务里调用。
type Publisher interface {
	PublishEntitlementChanged(ctx context.Context, evt events.EntitlementChanged) error
	// EnqueueChannelNotification 入队处理收件箱里的一条通知，id 是收件箱那一行的 ID。
	EnqueueChannelNotification(ctx context.Context, id string) error
	// EnqueueOrderSync 入队查一次单；同一订单短时间内重复入队只执行一次。
	EnqueueOrderSync(ctx context.Context, orderID string) error
}

// Deps 是 Service 的全部依赖，由 module.go 组装。
type Deps struct {
	Catalog       CatalogRepository
	Meters        MeterRepository
	Orders        OrderRepository
	Notifications ChannelNotificationRepository
	Entitlements  EntitlementRepository
	Quota         QuotaRepository
	UserData      UserDataStore
	Users         UserDirectory
	Publisher     Publisher
	Channels      Channels
	UoW           uow.UnitOfWork
	Logger        *slog.Logger
	Config        Config
	// Now 为 nil 时用 time.Now；测试用它控制时间。
	Now func() time.Time
}

// Config 是 billing 的可调参数，来自 billing.Config（module.go 转换），合法性由 billing.LoadConfig 保证，这里不再兜底。
type Config struct {
	// Location 是日历计算的时区：月份、额度周期的锚点按它算。
	Location *time.Location
	// OrderTTL 是 pending 订单的有效期。
	OrderTTL time.Duration
	// DefaultChannels 是客户端没有声明支付渠道时，各平台默认的渠道；不在其中的平台用全部已启用的渠道。
	DefaultChannels map[string][]string
}
