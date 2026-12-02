package domain

import "time"

// SubscriptionStatus 是渠道无关的订阅访问状态。
type SubscriptionStatus string

const (
	SubscriptionActive  SubscriptionStatus = "active"
	SubscriptionGrace   SubscriptionStatus = "grace"
	SubscriptionOnHold  SubscriptionStatus = "on_hold"
	SubscriptionExpired SubscriptionStatus = "expired"
	SubscriptionRevoked SubscriptionStatus = "revoked"
)

func (s SubscriptionStatus) Valid() bool {
	switch s {
	case SubscriptionActive, SubscriptionGrace, SubscriptionOnHold, SubscriptionExpired, SubscriptionRevoked:
		return true
	}
	return false
}

// Ownership 是商店交易的归属方式，必须读取验签字段，不能按有没有 appAccountToken 推断。
type Ownership string

const (
	OwnershipPurchased    Ownership = "purchased"
	OwnershipFamilyShared Ownership = "family_shared"
)

// OrderOrigin 区分客户端下单和渠道历史补录的订单。
type OrderOrigin string

const (
	OrderOriginClient  OrderOrigin = "client"
	OrderOriginChannel OrderOrigin = "channel"
)

// Subscription 是一条商店订阅链。CurrentTransactionID 把当前权益周期和具体交易关联起来，旧交易退款不会影响新周期。
type Subscription struct {
	ID                   string
	UserID               string
	ProductID            string
	ProductCode          string
	TierGroup            string
	Channel              string
	ChannelApp           string
	ChannelRef           string
	ChannelGroup         string
	HistoryRevision      string
	Status               SubscriptionStatus
	AutoRenew            bool
	Ownership            Ownership
	Sandbox              bool
	CurrentTransactionID string
	CurrentPeriodStart   time.Time
	CurrentPeriodEnd     time.Time
	GraceUntil           *time.Time
	PendingProductID     string
	PendingProductCode   string
	ObservedAt           time.Time
	ChannelRevokedAt     *time.Time
	NextSyncAt           *time.Time
	SyncedAt             *time.Time
	SyncError            string
	EndedAt              *time.Time
	DeletedAt            *time.Time
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

func (s *Subscription) source() Source {
	return Source{Type: SourceSubscription, ID: s.ID, UserID: s.UserID, Quantity: 1}
}

// SubscriptionFilter 是后台订阅列表的筛选条件。
type SubscriptionFilter struct {
	UserID        string
	Status        []SubscriptionStatus
	Channel       string
	AutoRenew     *bool
	ExpiresAtFrom *time.Time
	ExpiresAtTo   *time.Time
}

// StoreRevocation 是家庭共享等不发生资金退款的渠道撤销事实。
type StoreRevocation struct {
	ID            string
	OrderID       string
	UserID        string
	Channel       string
	TransactionID string
	ObservedAt    time.Time
	RevokedAt     time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// SubscriptionDetail 是后台订阅详情的全部关联事实。
type SubscriptionDetail struct {
	Subscription  *Subscription
	Orders        []*Order
	Revocations   []*StoreRevocation
	Notifications []*ChannelNotification
	Issues        []*Issue
	Segments      []*Segment
	Allowances    []*Allowance
	Buckets       []*Bucket
	ReclaimLogs   []*ReclaimLog
}
