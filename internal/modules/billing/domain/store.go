package domain

import (
	"context"
	"time"
)

// StoreProductRefKey 是商店上架项的 external_ref 里渠道商品 ID 的 key（Apple 的 productId）。
const StoreProductRefKey = "productId"

// Store 是客户端购买所需的商店能力。PreparePurchase 不做网络 IO；VerifyTransaction 只做本地验签和基本字段校验。
type Store interface {
	Channel
	PreparePurchase(orderID, productRef string) (*Invocation, error)
	VerifyTransaction(signedTransaction string) (StoreTransaction, error)
	ManageURL() string
	ProductKey(productRef string) string
}

// SubscriptionSource 提供两类权威数据：当前访问状态和具体交易流水。last transaction 不能代替完整流水。
type SubscriptionSource interface {
	Store
	Status(ctx context.Context, ref, group string) (StoreSnapshot, error)
	History(ctx context.Context, ref, group, revision string) (StoreHistoryPage, error)
}

// StoreTransaction 是验签后的渠道交易事实。金额未知时 AmountKnown=false、AmountCents=0、Currency 为空。
type StoreTransaction struct {
	Channel               string     `json:"channel"`
	ChannelApp            string     `json:"channel_app"`
	ChannelGroup          string     `json:"channel_group"`
	ProductRef            string     `json:"product_ref"`
	TransactionID         string     `json:"transaction_id"`
	OriginalTransactionID string     `json:"original_transaction_id"`
	AppAccountToken       string     `json:"app_account_token,omitempty"`
	AmountCents           int64      `json:"amount_cents"`
	Currency              string     `json:"currency,omitempty"`
	AmountKnown           bool       `json:"amount_known"`
	Ownership             Ownership  `json:"ownership"`
	Sandbox               bool       `json:"sandbox"`
	PurchaseDate          time.Time  `json:"purchase_date"`
	ExpiresDate           *time.Time `json:"expires_date,omitempty"`
	SignedDate            time.Time  `json:"signed_date"`
	RevocationDate        *time.Time `json:"revocation_date,omitempty"`
}

// StoreRenewal 是签名续期信息。AutoRenew 只控制续费与延期变更，不直接决定当前权益。
type StoreRenewal struct {
	AutoRenew           bool       `json:"auto_renew"`
	AutoRenewProductRef string     `json:"auto_renew_product_ref,omitempty"`
	SignedDate          time.Time  `json:"signed_date"`
	GraceUntil          *time.Time `json:"grace_until,omitempty"`
}

// StoreSnapshot 是当前访问状态。Transaction 是当前周期交易，Status 已由渠道适配层归一化。
type StoreSnapshot struct {
	ChannelApp   string
	ChannelGroup string
	Ref          string
	ProductRef   string
	Transaction  StoreTransaction
	Renewal      StoreRenewal
	Status       SubscriptionStatus
	ObservedAt   time.Time
}

// StoreHistoryPage 是一页具体交易。ExpectedRevision 必须与事务里锁定的游标一致，整页才能应用并推进。
type StoreHistoryPage struct {
	ExpectedRevision string
	Revision         string
	HasMore          bool
	Transactions     []StoreTransaction
}

// StoreEvent 是通知中的具体交易事件。ObservedAt 使用通知外层 signedDate，History 推导的事件使用交易 signedDate。
type StoreEvent struct {
	Kind           string           `json:"kind"`
	Transaction    StoreTransaction `json:"transaction"`
	Renewal        *StoreRenewal    `json:"renewal,omitempty"`
	ObservedAt     time.Time        `json:"observed_at"`
	NotificationID string           `json:"notification_id"`
}

func (e *StoreEvent) changesAccess() bool {
	switch e.Kind {
	case "REFUND", "REVOKE", "REFUND_REVERSED":
		return true
	}
	return false
}

// ApplyStoreStateInput 把当前状态、交易流水和交易事件送入同一个对齐事务；三者互不替代。
type ApplyStoreStateInput struct {
	OwnerID        string
	Current        *StoreSnapshot
	History        *StoreHistoryPage
	Event          *StoreEvent
	NotificationID string
	ClaimUnclaimed bool
}
