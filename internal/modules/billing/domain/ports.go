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

// CatalogRepository 管 products、product_listings。
type CatalogRepository interface {
	// CreateProduct 时编码已被使用返回 ErrProductCodeTaken。
	CreateProduct(ctx context.Context, v *Product) error
	// UpdateProduct 是乐观锁更新：v.Version 是读到的版本，成功后加 1；不存在返回 ErrProductNotFound，
	// 版本不是最新返回 ErrProductConflict。
	UpdateProduct(ctx context.Context, v *Product) error
	GetProduct(ctx context.Context, id string) (*Product, error)
	// ProductByCode 不存在返回 ErrProductNotFound。
	ProductByCode(ctx context.Context, code string) (*Product, error)
	// ProductsByIDs 里不存在的 ID 不出现在结果中。
	ProductsByIDs(ctx context.Context, ids []string) ([]*Product, error)
	ListProducts(ctx context.Context, f ProductFilter, s page.Sort, p page.Request) (page.Result[*Product], error)
	// ProductsByStatus 是这些状态的全部商品，按创建时间排序。
	ProductsByStatus(ctx context.Context, statuses []ProductStatus) ([]*Product, error)

	// CreateListing 时同一 (渠道, 渠道应用, 渠道商品标识) 已有上架项返回 ErrListingTaken。
	CreateListing(ctx context.Context, v *Listing) error
	// UpdateListing 是乐观锁更新；错误同 UpdateProduct（ErrListingNotFound、ErrListingConflict）。
	UpdateListing(ctx context.Context, v *Listing) error
	GetListing(ctx context.Context, id string) (*Listing, error)
	// ListingByExternalRef 包含已下架和归档上架项，供历史商店交易恢复商品映射。
	ListingByExternalRef(ctx context.Context, channel, channelApp, externalKey string) (*Listing, error)
	// ListingsByProduct 按 sort、创建时间排序。
	ListingsByProduct(ctx context.Context, productID string) ([]*Listing, error)
	// ListingsByProducts 是这些商品的全部上架项，按 sort、创建时间排序。
	ListingsByProducts(ctx context.Context, productIDs []string) ([]*Listing, error)
	// ActiveListings 是全部 active 的上架项（商品列表据此按端过滤），按 sort、创建时间排序。
	ActiveListings(ctx context.Context) ([]*Listing, error)
}

// OrderRepository 管 orders。
type OrderRepository interface {
	// Create 时同一用户的 Idempotency-Key 已被使用返回 ErrIdempotencyKeyTaken（调用方读出已有订单比较参数）。
	Create(ctx context.Context, v *Order) error
	Get(ctx context.Context, id string) (*Order, error)
	// OrderByChannelTxn 按渠道交易号查找；不存在返回 ErrOrderNotFound。
	OrderByChannelTxn(ctx context.Context, channel, txnID string) (*Order, error)
	// LockByChannelTxn 按渠道交易号锁定订单；不存在返回 ErrOrderNotFound。
	LockByChannelTxn(ctx context.Context, channel, txnID string) (*Order, error)
	// SaveStoreOrder 用验签交易回填预建订单，或保存历史订单的金额、归属、订阅周期与支付状态。
	SaveStoreOrder(ctx context.Context, v *Order) error
	// OrdersBySubscription 是订阅的全部交易订单，按购买时间排序。
	OrdersBySubscription(ctx context.Context, subscriptionID string) ([]*Order, error)
	// GetByIdempotencyKey 不存在返回 ErrOrderNotFound。
	GetByIdempotencyKey(ctx context.Context, userID, key string) (*Order, error)
	// SetInvocation 保存预下单的结果：调起参数和它的有效期（inv.ExpiresAt，调用方已截到订单有效期）、付款人、环境。只在
	// 订单是 pending、订单有效期和参数有效期都晚于 usableAfter 时生效（同一条写入里判断），返回是否写入：不满足时不写，
	// 返回 false，调用方不能再把这份参数交给客户端。订单不存在返回 ErrOrderNotFound。
	SetInvocation(ctx context.Context, id string, inv Invocation, usableAfter time.Time) (bool, error)
	// Lock 读出订单并加行锁，必须在事务里调用。
	Lock(ctx context.Context, id string) (*Order, error)
	// MarkPaid 把 pending 或 closed 订单改为 paid，同时写入发放结果、清零核对失败的记录；已经是 paid 时什么也不做（不检查
	// 交易号）；渠道交易号已入账到别的订单返回 ErrChannelTxnTaken。
	MarkPaid(ctx context.Context, id, channelTxnID string, paidAt time.Time, f Fulfillment) error
	// MarkDeliveryConfirmed 记下向渠道确认发货的时刻：只对发放了权益、还没记过的订单生效，已记过的不改。
	MarkDeliveryConfirmed(ctx context.Context, id string, at time.Time) error
	// UnconfirmedDeliveries 是这些渠道上发放了权益、还没向渠道确认发货、入账不晚于 paidBefore、核对没有在退避中（NextCheckAt
	// 为空或不晚于 now）的订单，按入账时间排序，最多 limit 个。
	UnconfirmedDeliveries(ctx context.Context, channels []string, paidBefore, now time.Time, limit int) ([]*Order, error)
	// ScheduleCheck 记一次定时任务取出核对：次数加 1、下次可再取的时刻改为 next，返回加 1 后的次数。
	ScheduleCheck(ctx context.Context, id string, next time.Time) (int, error)
	// MarkClosed 把 pending 订单改为 closed，订单已不是 pending 时返回 false。
	MarkClosed(ctx context.Context, id string, closedAt time.Time) (bool, error)
	// DueOrders 是 ExpiresAt 已到、核对没有在退避中（NextCheckAt 为空或不晚于 now）的 pending 订单，按 ExpiresAt 排序，
	// 最多 limit 条。
	DueOrders(ctx context.Context, now time.Time, limit int) ([]*Order, error)
	// AddRefunded 把退款成功的金额累加到订单的已退金额。
	AddRefunded(ctx context.Context, id string, cents int64) error
	// HasPaid 报告用户有没有付款成功过的订单（status = paid，后来退款了也算）。
	HasPaid(ctx context.Context, userID string) (bool, error)
	// PageByUser 按 created_at、id 倒序分页；cursor 非法返回 ErrInvalidCursor。
	PageByUser(ctx context.Context, userID, cursor string, limit int) (items []*Order, nextCursor string, err error)
	ListOrders(ctx context.Context, f OrderFilter, s page.Sort, p page.Request) (page.Result[*Order], error)
}

// RefundRepository 管 refunds。
type RefundRepository interface {
	// CreateRefund 时同一订单的 Idempotency-Key 已被使用返回 ErrRefundKeyTaken。
	CreateRefund(ctx context.Context, v *Refund) error
	// GetRefund 不存在返回 ErrRefundNotFound。
	GetRefund(ctx context.Context, id string) (*Refund, error)
	// LockRefund 读出退款并加行锁，必须在事务里调用；不存在返回 ErrRefundNotFound。
	LockRefund(ctx context.Context, id string) (*Refund, error)
	// RefundByChannelRefundID 按渠道的退款单号查找；不存在返回 ErrRefundNotFound。
	RefundByChannelRefundID(ctx context.Context, channel, channelRefundID string) (*Refund, error)
	// RefundByKey 不存在返回 ErrRefundNotFound。
	RefundByKey(ctx context.Context, orderID, key string) (*Refund, error)
	// RefundsByOrder 是订单的全部退款，按创建先后排序。
	RefundsByOrder(ctx context.Context, orderID string) ([]*Refund, error)
	// SaveRefund 保存状态、渠道退款单号、原因和成功时间。
	SaveRefund(ctx context.Context, v *Refund) error
	// ReverseRefund 只允许 succeeded → reversed 成功一次。
	ReverseRefund(ctx context.Context, v *Refund) (bool, error)
	// DueRefunds 是还没有结果（pending、abnormal）、updated_at 不晚于 before 的退款 ID，按 updated_at 排序，最多 limit 个。
	DueRefunds(ctx context.Context, before time.Time, limit int) ([]string, error)
	ListRefunds(ctx context.Context, f RefundFilter, s page.Sort, p page.Request) (page.Result[*Refund], error)
}

// IssueRepository 管 payment_issues（待处理记录）。
type IssueRepository interface {
	// RecordIssue 时同一个未处理的 DedupeKey 已有记录返回 false；已处理的记录重新打开并追加详情。
	RecordIssue(ctx context.Context, v *Issue) (bool, error)
	// ResolveIssue 把 open 的记录标记为已处理；已处理是幂等成功，不存在返回 ErrIssueNotFound。
	ResolveIssue(ctx context.Context, id, staffID, resolution string, at time.Time) error
	PageIssues(ctx context.Context, f IssueFilter, p page.Request) (page.Result[*Issue], error)
	IssuesByOrder(ctx context.Context, orderID string) ([]*Issue, error)
	IssuesByUser(ctx context.Context, userID string) ([]*Issue, error)
}

// AwardRepository 管 awards。
type AwardRepository interface {
	// CreateAward 时用户已经领过免费试用返回 ErrTrialUsed（每人只能领一次，含已收回的）；员工或业务发放的幂等键已被
	// 使用返回 ErrAwardKeyTaken。
	CreateAward(ctx context.Context, v *Award) error
	// GetAward 不存在返回 ErrAwardNotFound。
	GetAward(ctx context.Context, id string) (*Award, error)
	// LockAward 读出授予并加行锁，必须在事务里调用；不存在返回 ErrAwardNotFound。
	LockAward(ctx context.Context, id string) (*Award, error)
	// RevokeAward 记下收回的时间、员工和原因。
	RevokeAward(ctx context.Context, id string, at time.Time, staffID, reason string) error
	// TrialClaimed 报告用户领过免费试用（含已收回的）。
	TrialClaimed(ctx context.Context, userID string) (bool, error)
	// TrialClaims 是领过免费试用的人数（含已收回的，与每人一次同口径）。
	TrialClaims(ctx context.Context) (int64, error)
	PageAwardsByUser(ctx context.Context, userID string, p page.Request) (page.Result[*Award], error)
	// AwardByKey 按员工和幂等键查授予；不存在返回 ErrAwardNotFound。
	AwardByKey(ctx context.Context, staffID, key string) (*Award, error)
}

// TrialRepository 管 trials：全项目一行。
type TrialRepository interface {
	// GetTrial 读设置；从没保存过时返回未启用、版本 0 的设置。
	GetTrial(ctx context.Context) (*Trial, error)
	// SaveTrial 是乐观锁保存（upsert）：v.Version 是读到的版本，成功后加 1；版本不是最新返回 ErrTrialConflict。
	SaveTrial(ctx context.Context, v *Trial) error
	// LockTrial 读出设置并加共享锁，必须在事务里调用：领取期间设置不能被修改，修改等领取提交后再执行。
	LockTrial(ctx context.Context) (*Trial, error)
}

// RedeemRepository 管 redeem_batches、redeem_codes、redeem_claims。
type RedeemRepository interface {
	// CreateRedeemBatch 写入批次和它的全部码（规范化后的哈希），在一个事务里。
	CreateRedeemBatch(ctx context.Context, b *RedeemBatch, hashes []string) error
	RedeemBatchByKey(ctx context.Context, staffID, key string) (*RedeemBatch, error)
	ListRedeemBatches(ctx context.Context, f RedeemBatchFilter, p page.Request) (page.Result[*RedeemBatchDetail], error)
	RedeemBatchDetail(ctx context.Context, id string) (*RedeemBatchDetail, error)
	// GetRedeemBatch 不存在返回 ErrRedeemBatchNotFound。
	GetRedeemBatch(ctx context.Context, id string) (*RedeemBatch, error)
	// ClaimRedeemCode 把未兑换的码标记为被 userID 在 at 兑换（同一条 SQL 判断状态，并发兑换只有一个成功），返回码；
	// 码不存在或不是 unused 返回 ErrRedeemCodeInvalid。
	ClaimRedeemCode(ctx context.Context, hash, userID string, at time.Time) (*RedeemCode, error)
	// GetRedeemCode 不存在返回 ErrRedeemCodeInvalid。
	GetRedeemCode(ctx context.Context, hash string) (*RedeemCode, error)
	// InsertRedeemClaim 记下用户兑换过这一批，已经兑换过返回 false。
	InsertRedeemClaim(ctx context.Context, batchID, userID string) (bool, error)
	// SetRedeemCodeAward 记下兑换产生的授予。
	SetRedeemCodeAward(ctx context.Context, hash, awardID string) error
	// ActiveRedeemBatches 是全部没作废的批次，按创建时间排序。
	ActiveRedeemBatches(ctx context.Context) ([]*RedeemBatch, error)
	// VoidRedeemBatch 把批次和其中没兑换的码作废，记下员工和原因；不存在返回 ErrRedeemBatchNotFound。
	VoidRedeemBatch(ctx context.Context, id, staffID, reason string) error
	// VoidRedeemCode 作废一个码（没兑换的、已兑换的都可以），返回作废前的码；不存在返回 ErrRedeemCodeInvalid。
	VoidRedeemCode(ctx context.Context, hash, staffID, reason string) (*RedeemCode, error)
	// RedeemedAwards 是这一批已兑换的码产生的授予 ID，按 ID 排序。
	RedeemedAwards(ctx context.Context, batchID string) ([]string, error)
}

// PromotionRepository 管 promotions、promotion_redemptions。
type PromotionRepository interface {
	// CreatePromotion 时优惠码已被使用返回 ErrPromotionCodeTaken。
	CreatePromotion(ctx context.Context, v *Promotion) error
	// UpdatePromotion 是乐观锁更新（不改 Used）：不存在返回 ErrPromotionNotFound，版本不是最新返回 ErrPromotionConflict，
	// 优惠码已被使用返回 ErrPromotionCodeTaken。
	UpdatePromotion(ctx context.Context, v *Promotion) error
	// GetPromotion 不存在返回 ErrPromotionNotFound。
	GetPromotion(ctx context.Context, id string) (*Promotion, error)
	// PromotionByCode 按规范化的优惠码找，不存在返回 ErrPromotionNotFound。
	PromotionByCode(ctx context.Context, code string) (*Promotion, error)
	// AutoPromotions 是 active、不需要优惠码的优惠，按创建先后排序。
	AutoPromotions(ctx context.Context) ([]*Promotion, error)
	ListPromotions(ctx context.Context, f PromotionFilter, p page.Request) (page.Result[*Promotion], error)
	// AllPromotions 是全部优惠，按创建时间排序。
	AllPromotions(ctx context.Context) ([]*Promotion, error)
	// UsedPromotions 是用户占用着（预占或已核销）的优惠 ID，去重。
	UsedPromotions(ctx context.Context, userID string) ([]string, error)
	// ReservePromotion 为订单预占一次优惠，必须在事务里调用：名额用条件更新判断（used < total_limit），用完返回
	// ErrPromotionExhausted；每人一次的优惠这个用户已经占用着返回 ErrPromotionUsed（部分唯一索引保证）。
	ReservePromotion(ctx context.Context, r *Redemption, totalLimit int64) error
	// ReleaseRedemption 释放订单预占的优惠（关单、不发放时），名额还回去；没有预占的什么也不做。
	ReleaseRedemption(ctx context.Context, orderID string) error
	// ConsumeRedemption 核销订单的优惠（入账时），返回核销的占用（带下单时的赠送快照），必须在事务里调用。已经释放的（关单
	// 后才收到支付）重新占用名额，不看上限：钱已经按优惠价收了；但每人一次的优惠这个用户已经用在别的订单上时不再核销，返回
	// nil。没有占用或已经核销过的也返回 nil。
	ConsumeRedemption(ctx context.Context, orderID string) (*Redemption, error)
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
	GetNotification(ctx context.Context, id string) (*ChannelNotification, error)
	ListNotifications(ctx context.Context, f NotificationFilter, p page.Request) (page.Result[*ChannelNotification], error)
	NotificationsByOrder(ctx context.Context, orderNumber string) ([]*ChannelNotification, error)
	RequeueNotification(ctx context.Context, id string) error
	// LockClaimable 按通知外层 signedDate、通知 ID 排序并锁定一个订阅链的 pending / unclaimed 事件。
	// pending 也参与认领，关闭“worker 刚置 unclaimed、客户端已查完”之间的丢事件窗口。
	LockClaimable(ctx context.Context, channel, originalTransactionID string) ([]*ChannelNotification, error)
	// NotificationsByOriginalTransaction 是后台详情用的只读查询。
	NotificationsByOriginalTransaction(ctx context.Context, channel, originalTransactionID string) ([]*ChannelNotification, error)
}

// SubscriptionRepository 管 subscriptions 和 subscription_revocations。
type SubscriptionRepository interface {
	CreateSubscription(ctx context.Context, v *Subscription) error
	GetSubscription(ctx context.Context, id string) (*Subscription, error)
	LockSubscription(ctx context.Context, id string) (*Subscription, error)
	SubscriptionByChannelRef(ctx context.Context, channel, channelApp, ref string) (*Subscription, error)
	LockSubscriptionByChannelRef(ctx context.Context, channel, channelApp, ref string) (*Subscription, error)
	SaveSubscription(ctx context.Context, v *Subscription) error
	PageSubscriptionsByUser(ctx context.Context, userID, cursor string, limit int) (items []*Subscription, nextCursor string, err error)
	SubscriptionsByUser(ctx context.Context, userID string) ([]*Subscription, error)
	DueSubscriptions(ctx context.Context, now time.Time, limit int) ([]string, error)
	ListSubscriptions(ctx context.Context, f SubscriptionFilter, p page.Request) (page.Result[*Subscription], error)
	// RecordRevocation 按渠道交易号幂等保存家庭共享撤销，只让更新的观察时间覆盖旧事实。
	RecordRevocation(ctx context.Context, v *StoreRevocation) (bool, error)
	RevocationsBySubscription(ctx context.Context, subscriptionID string) ([]*StoreRevocation, error)
}

// UserDataStore 是 billing 里按用户存的、注销时要删除的数据：会员时长、时段、快照和变动记录。
// 订单是财务记录，只存 user_id，注销后保留。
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
	PublishMembershipChanged(ctx context.Context, evt events.MembershipChanged) error
	// EnqueueChannelNotification 入队处理收件箱里的一条通知，id 是收件箱那一行的 ID。
	EnqueueChannelNotification(ctx context.Context, id string) error
	// EnqueueOrderSync 入队查一次单；同一订单短时间内重复入队只执行一次。
	EnqueueOrderSync(ctx context.Context, orderID string) error
	// EnqueueRefund 入队向渠道发起或对齐一笔退款（Service.ProcessRefund）；同一退款短时间内重复入队只执行一次。
	EnqueueRefund(ctx context.Context, refundID string) error
	// EnqueueAwardRevoke 为批次作废后的一个授予入队收回；任务幂等。
	EnqueueAwardRevoke(ctx context.Context, awardID, batchID, staffID, reason string) error
	// EnqueueSubscriptionSync 入队一个原交易号的一次 Status 与一页 History 对齐。
	EnqueueSubscriptionSync(ctx context.Context, subscriptionID string) error
}

// SubscriptionMetrics 记录订阅对齐的结果与事务耗时，实现方只使用低基数标签。
type SubscriptionMetrics interface {
	ObserveSubscriptionSync(ctx context.Context, channel, status, errorType string, sandbox bool, duration time.Duration)
}

// Deps 是 Service 的全部依赖，由 module.go 组装。
type Deps struct {
	Catalog       CatalogRepository
	Orders        OrderRepository
	Refunds       RefundRepository
	Issues        IssueRepository
	Awards        AwardRepository
	Trials        TrialRepository
	Redeem        RedeemRepository
	Promotions    PromotionRepository
	Notifications ChannelNotificationRepository
	Subscriptions SubscriptionRepository
	Memberships   MembershipRepository
	UserData      UserDataStore
	Users         UserDirectory
	Publisher     Publisher
	Channels      Channels
	UoW           uow.UnitOfWork
	Logger        *slog.Logger
	Metrics       SubscriptionMetrics
	Config        Config
	// Now 为 nil 时用 time.Now；测试用它控制时间。
	Now func() time.Time
}

// Config 是 billing 的可调参数，来自 billing.Config（module.go 转换），合法性由 billing.LoadConfig 保证，这里不再兜底。
type Config struct {
	// Location 是日历计算的时区：会员时长按它算日历上的月份。
	Location *time.Location
	// OrderTTL 是 pending 订单的有效期。
	OrderTTL time.Duration
	// DefaultChannels 是客户端没有声明支付渠道时，各平台默认的渠道；不在其中的平台用全部已启用的渠道。
	DefaultChannels map[string][]string
	// RedeemPlatforms 是能用兑换码的端（X-Client-Platform）。
	RedeemPlatforms []string
	// Currency 是项目的币种（ISO 4217，大写）：上架项价格、优惠的减价金额、兑换码结算价都按它，我方定价的新订单记下它。
	// 每个启用的我方定价渠道都能收这个币种，由配置校验保证。
	Currency string
}
