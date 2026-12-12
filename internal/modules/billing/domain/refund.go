package domain

import "time"

// RefundStatus 是退款单的状态。
type RefundStatus string

const (
	// RefundPending 是已发起、等渠道的结果；发起时就预留金额。
	RefundPending RefundStatus = "pending"
	// RefundSucceeded 是已退款：同一事务里累加订单的已退金额、收回权益。
	RefundSucceeded RefundStatus = "succeeded"
	// RefundFailed 是渠道拒绝或关闭了这笔退款，钱没有退出去，释放预留的金额。
	RefundFailed RefundStatus = "failed"
	// RefundAbnormal 是渠道退款异常（如微信支付退到已注销的银行卡），要在渠道的商户平台人工处理；仍占用金额，处理后渠道
	// 可能把它改为成功，所以定时对齐照常查询。
	RefundAbnormal RefundStatus = "abnormal"
	// RefundReversed 是渠道退款已反转，不再占用可退余额。
	RefundReversed RefundStatus = "reversed"
)

// open 报告退款还会不会变化：pending、abnormal 由定时任务继续向渠道对齐。
func (s RefundStatus) open() bool { return s == RefundPending || s == RefundAbnormal }

// reserves 报告退款是否占用订单的可退余额。
func (s RefundStatus) reserves() bool { return s != RefundFailed && s != RefundReversed }

// RefundInitiator 是谁发起的退款。
type RefundInitiator string

const (
	RefundByStaff   RefundInitiator = "staff"
	RefundBySystem  RefundInitiator = "system"
	RefundByChannel RefundInitiator = "channel"
)

// Refund 是一笔退款。防重复退款靠三层：发起时锁订单、按 (订单, Idempotency-Key) 去重并预留金额（未失败的退款合计不超过
// 实付）；发给渠道的退款单号是退款 ID，渠道按它去重，结果不确定时用同一个单号重试或查询；渠道的结果对齐到退款单时锁住
// 它，只从 pending、abnormal 变一次，收回权益随这一次变化执行。
type Refund struct {
	ID          string
	OrderID     string
	UserID      string
	Channel     string
	AmountCents int64
	Currency    string
	Status      RefundStatus
	Initiator   RefundInitiator
	// StaffID 是发起的员工，系统发起时为空。
	StaffID string
	// Reason 会发给渠道（出现在用户的退款消息里），不带内部细节。
	Reason string
	// Note 是内部说明，只存库，不发给渠道。
	Note           string
	IdempotencyKey string
	// ChannelRefundID 是渠道的退款单号，受理后写入。
	ChannelRefundID string
	// Failure 是 failed、abnormal 的原因，给人看。
	Failure       string
	AmountKnown   bool
	RevokesAccess bool
	ObservedAt    *time.Time
	ReversedAt    *time.Time
	SucceededAt   *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// Number 是发给渠道的商户退款单号。
func (r *Refund) Number() string { return RefundNumber(r.ID) }

// IssueKind 是待处理记录的种类。
type IssueKind string

const (
	// IssueNotificationFailed 是通知处理失败（金额不符、重复支付、找不到订单等），通知本身记为 failed。
	IssueNotificationFailed IssueKind = "notification_failed"
	// IssuePaymentMismatch 是查单或关单扫描查到的支付与订单不符（渠道、应用、金额、币种），不入账。
	IssuePaymentMismatch IssueKind = "payment_mismatch"
	// IssueDuplicatePayment 是订单已被另一笔交易支付过，后到的那笔要退款。
	IssueDuplicatePayment IssueKind = "duplicate_payment"
	// IssueIneligiblePayment 是入账时判断已不通过（如付款前订阅出现、买了更高级别），不发放，已自动发起全额退款。
	IssueIneligiblePayment IssueKind = "ineligible_payment"
	IssueRefundFailed      IssueKind = "refund_failed"
	// IssueRefundBlocked 是退款暂时发不出去（商户在渠道的余额不足）：退款单保持 pending，补足余额后定时对齐用原单号重试。
	IssueRefundBlocked  IssueKind = "refund_blocked"
	IssueRefundAbnormal IssueKind = "refund_abnormal"
	// IssueRefundUnavailable 是要自动退款，但订单的渠道不能退款或已停用。
	IssueRefundUnavailable IssueKind = "refund_unavailable"
	// IssueOrderCheckFailed 是定时任务向渠道核对订单（过期关单、确认发货）连续失败多次，仍在退避重试。
	IssueOrderCheckFailed       IssueKind = "order_check_failed"
	IssueDuplicateSubscription  IssueKind = "duplicate_subscription"
	IssueStoreProductUnmapped   IssueKind = "store_product_unmapped"
	IssueOwnershipConflict      IssueKind = "ownership_conflict"
	IssueSubscriptionSyncFailed IssueKind = "subscription_sync_failed"
	IssueDeletedUserTransaction IssueKind = "deleted_user_transaction"
)

// IssueStatus 是待处理记录的状态。
type IssueStatus string

const (
	IssueOpen     IssueStatus = "open"
	IssueResolved IssueStatus = "resolved"
)

// Issue 是一条待处理记录：钱收了但不该发放、退款没有成功等要人工处理的情况。同一个问题按 DedupeKey 只记一条。
type Issue struct {
	ID             string
	Kind           IssueKind
	DedupeKey      string
	UserID         string
	OrderID        string
	RefundID       string
	NotificationID string
	Detail         string
	Status         IssueStatus
	ResolvedBy     string
	Resolution     string
	ResolvedAt     *time.Time
	CreatedAt      time.Time
}
