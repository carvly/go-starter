// Package events 是 billing 的公开事件契约：只有纯数据类型，只依赖标准库。
//
// 两个方向：
//   - MembershipChanged 由 billing 发布，业务模块消费（发布方定义契约）；
//   - GrantRequested 是入站事件：业务模块请求发放会员，唯一的消费方 billing 定义契约。业务模块不 import 本包，只依赖
//     自己 domain 里的端口，由组合根适配器在业务事务里入队。
//
// Kind 和 JSON 字段名发布后不能改：队列里的存量任务按它们找 worker、反序列化，只能新增可选字段。
package events

import "time"

// GrantRequestedKind 由 billing/jobs 的 TestGrantRequestedKind_IsFrozen 锁死。
const GrantRequestedKind = "billing_grant_requested"

// GrantRequested 是业务模块请求给用户发放一段会员（邀请奖励、签到奖励、活动赠送等业务自己的玩法）：不经支付，直接给
// “级别 + 时长”，按放置规则排队，后台“授予记录”里来源是“业务发放”，可以收回。按 GrantID 幂等。
type GrantRequested struct {
	// GrantID 由业务方生成（建议用业务记录的 UUID），重复投递只发一次；同一个 GrantID 的用户、级别、时长不能变。
	GrantID string `json:"grant_id"`
	UserID  string `json:"user_id"`
	// Level 是会员级别，必须是已登记的级别。
	Level int `json:"level"`
	// Duration 是时长，如 P7D、P1M，不超过 P10Y。
	Duration string `json:"duration"`
	// Reason 是给运营看的发放原因，如“邀请 3 位好友奖励”。
	Reason string `json:"reason"`
}

func (GrantRequested) Kind() string { return GrantRequestedKind }

// MembershipChangedKind 由 billing/jobs 的 TestMembershipChangedKind_IsFrozen 锁死。
const MembershipChangedKind = "billing_membership_changed"

// 级别变化的原因（MembershipChanged.Reason），只用于日志和展示，消费方不要据此分支。
const (
	ReasonPurchase = "purchase"
	ReasonRefund   = "refund"
	ReasonExpired  = "expired"
	ReasonStarted  = "started"
	// ReasonAward 是不经支付的授予（免费试用、兑换码、运营发放、补偿、业务发放）；ReasonRevoked 是授予被收回或订阅被撤销。
	ReasonAward   = "award"
	ReasonRevoked = "revoked"
	// ReasonSubscription 是订阅开通、续费、升降级、恢复或状态变化。
	ReasonSubscription = "subscription"
)

// MembershipChanged 在用户的会员级别变化时发布（同级续费、同级的卡接上不发）。它携带的是变化后的状态，不是增量：
// 消费方按 UserID 记下处理过的最大 Version，不大于它的直接丢弃，所以重复投递和乱序都不影响结果。
type MembershipChanged struct {
	UserID string `json:"user_id"`
	// Level 是变化后的级别，0 表示没有会员。
	Level         int `json:"level"`
	PreviousLevel int `json:"previous_level"`
	// ValidUntil 是发布时这个级别最晚到什么时候会再变；为空表示没有已知的变化时刻。
	ValidUntil *time.Time `json:"valid_until,omitempty"`
	// Version 对同一个 UserID 单调递增。
	Version int64 `json:"version"`
	// Reason 只用于日志和展示，取值见 ReasonPurchase 等。
	Reason     string    `json:"reason"`
	OccurredAt time.Time `json:"occurred_at"`
}

func (MembershipChanged) Kind() string { return MembershipChangedKind }
