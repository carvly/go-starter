package domain

import (
	"context"
	"time"
)

// AwardSource 是授予的来源。
type AwardSource string

const (
	AwardTrial        AwardSource = "trial"        // 免费试用
	AwardRedeem       AwardSource = "redeem"       // 兑换码
	AwardAdmin        AwardSource = "admin"        // 运营发放
	AwardCompensation AwardSource = "compensation" // 故障补偿
	AwardBusiness     AwardSource = "business"     // 业务模块请求的发放（events.GrantRequested）
)

// Award 是一次不经支付的授予：按一个商品的 grants 发放，派生的时段、发放计划、额度桶与订单发放的完全一样（来源是
// award），只是没有金额。一次性额度的桶种类是 award，不算用户花钱买的。收回时一律收回，不看商品的退款策略。
type Award struct {
	ID     string
	UserID string
	Source AwardSource
	// SourceRef 是来源对象：兑换码批次 ID、免费试用 ID；运营发放、补偿、业务发放为空。
	SourceRef string
	ProductID string
	// Quantity 与订单相同：时长型商品是几个计费周期，消耗型是几件。
	Quantity int64
	// Duration 只对免费试用有值：时长按它算，不按商品的计费周期。
	Duration string
	// TierGroup 只对免费试用有值：同一用户在同一档位组只能试用一次，由唯一索引保证。
	TierGroup string
	// StaffID 是发放的员工，不是员工发放的为空；Reason 是发放原因（给人看）。
	StaffID string
	Reason  string
	// IdempotencyKey 是员工发放的防重键，业务发放是 GrantID；试用和兑换为空。
	IdempotencyKey string
	RevokedAt      *time.Time
	RevokedBy      string
	RevokeReason   string
	CreatedAt      time.Time
}

func (a *Award) source() Source {
	return Source{Type: SourceAward, ID: a.ID, UserID: a.UserID, Quantity: a.Quantity, Duration: a.Duration}
}

// EligibilityQuery 是一次资格判断的对象：谁、在哪个端、想买哪个商品、领哪份试用或用哪个优惠。
type EligibilityQuery struct {
	UserID string
	// ProductID 是要买的商品；判断试用时是试用的内容商品。
	ProductID string
	// TrialID 只在判断免费试用时有值。
	TrialID string
	// PromotionID 只在判断优惠时有值。
	PromotionID string
	Client      ClientContext
}

// EligibilityRule 是业务的资格规则（新用户、注册多久以内、绑定过手机号等），由组合根按名字登记
// （billing.Module.AddEligibilityRule），商品的购买资格、免费试用、优惠按名字引用。规则只读，不改数据。
type EligibilityRule func(ctx context.Context, q EligibilityQuery) (bool, error)
