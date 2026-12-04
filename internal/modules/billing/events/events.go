// Package events 是 billing 的公开事件契约：只有纯数据类型，只依赖标准库。
//
// 两个方向：
//   - EntitlementChanged 由 billing 发布，业务模块消费（发布方定义契约）；
//   - UsageRecorded、GrantRequested 是入站事件：多个业务模块上报用量、请求发放，唯一的消费方 billing 定义契约。
//     业务模块不 import 本包，只依赖自己 domain 里的端口，由组合根适配器在业务事务里入队。
//
// Kind 和 JSON 字段名发布后不能改：队列里的存量任务按它们找 worker、反序列化，只能新增可选字段。
package events

import "time"

// UsageRecordedKind 由 billing/jobs 的 TestUsageRecordedKind_IsFrozen 锁死。
const UsageRecordedKind = "billing_usage_recorded"

// UsageRecorded 是业务模块上报的一笔用量。billing 按 Meter 的费率计价后扣减额度，按 UsageID 幂等。
type UsageRecorded struct {
	// UsageID 由业务方生成（建议用业务记录的 UUID），重复投递只扣一次。
	UsageID string `json:"usage_id"`
	UserID  string `json:"user_id"`
	// Meter 是计量项编码，如 chat_tokens。
	Meter string `json:"meter"`
	// Quantity 是用量，单位由计量项定义，必须大于 0。
	Quantity int64 `json:"quantity"`
	// OccurredAt 是用量发生的时刻：按它选费率和可用的额度桶，不按处理时刻。
	OccurredAt time.Time `json:"occurred_at"`
}

func (UsageRecorded) Kind() string { return UsageRecordedKind }

// GrantRequestedKind 由 billing/jobs 的 TestGrantRequestedKind_IsFrozen 锁死。
const GrantRequestedKind = "billing_grant_requested"

// GrantRequested 是业务模块请求把一个商品的权益发给用户（邀请奖励、签到奖励、活动赠送等业务自己的玩法）：不经支付，
// 派生的权益与买了这件商品相同，后台“授予记录”里来源是“业务发放”，可以收回。按 GrantID 幂等。
type GrantRequested struct {
	// GrantID 由业务方生成（建议用业务记录的 UUID），重复投递只发一次。
	GrantID string `json:"grant_id"`
	UserID  string `json:"user_id"`
	// ProductCode 是已发布商品的编码，如 invite_reward_7d。
	ProductCode string `json:"product_code"`
	// Quantity 是份数：时长型商品是几个计费周期，消耗型是几件；0 按 1。
	Quantity int64 `json:"quantity,omitempty"`
	// Reason 是给运营看的发放原因，如“邀请 3 位好友奖励”。
	Reason string `json:"reason"`
}

func (GrantRequested) Kind() string { return GrantRequestedKind }

// EntitlementChangedKind 由 billing/jobs 的 TestEntitlementChangedKind_IsFrozen 锁死。
const EntitlementChangedKind = "billing_entitlement_changed"

// 权益的种类。
const (
	EntitlementTier    = "tier"
	EntitlementFeature = "feature"
)

// 权益变化的原因（EntitlementChanged.Reason），只用于日志和展示，消费方不要据此分支。
const (
	ReasonPurchase = "purchase"
	ReasonRefund   = "refund"
	ReasonExpired  = "expired"
	ReasonStarted  = "started"
	// ReasonAward 是不经支付的授予（免费试用、兑换码、运营发放、补偿、业务发放）；ReasonRevoked 是授予被收回。
	ReasonAward   = "award"
	ReasonRevoked = "revoked"
)

// EntitlementChanged 在用户某个档位组或功能开关的有效结果变化时发布。它携带的是变化后的状态，不是增量：
// 消费方按 (UserID, Type, Name) 记下处理过的最大 Version，不大于它的直接丢弃，所以重复投递和乱序都不影响结果。
type EntitlementChanged struct {
	UserID string `json:"user_id"`
	// Type 是 tier（档位组）或 feature（功能开关）。
	Type string `json:"type"`
	// Name 是档位组名（如 plan）或功能 key。
	Name string `json:"name"`
	// Level 是变化后的级别：档位级别，功能开关有为 1；0 表示没有。
	Level         int `json:"level"`
	PreviousLevel int `json:"previous_level"`
	// ValidUntil 是发布时这个结果最晚到什么时候会再变；为空表示没有已知的变化时刻。
	ValidUntil *time.Time `json:"valid_until,omitempty"`
	// Version 对同一个 (UserID, Type, Name) 单调递增。
	Version int64 `json:"version"`
	// Reason 只用于日志和展示，取值见 ReasonPurchase 等。
	Reason     string    `json:"reason"`
	OccurredAt time.Time `json:"occurred_at"`
}

func (EntitlementChanged) Kind() string { return EntitlementChangedKind }
