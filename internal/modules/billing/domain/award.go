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

// Award 是一次不经支付的授予：直接给“级别 + 时长”，不引用商品，派生一份会员卡时长（来源是 award）。收回时截到现在，
// 后面排队的时长接上。
type Award struct {
	ID     string
	UserID string
	Source AwardSource
	// SourceRef 是来源对象：兑换码批次 ID；其它来源为空。
	SourceRef string
	Level     int
	Duration  string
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

// EligibilityQuery 是一次资格判断的对象：谁、在哪个端、领免费试用还是用哪个优惠（买哪个商品）。
type EligibilityQuery struct {
	UserID string
	// ProductID 只在判断优惠时有值：要买的商品。
	ProductID string
	// Trial 在判断免费试用时为 true。
	Trial bool
	// PromotionID 只在判断优惠时有值。
	PromotionID string
	Client      ClientContext
}

// EligibilityRule 是业务的资格规则（新用户、注册多久以内、绑定过手机号等），由组合根按名字登记
// （billing.Module.AddEligibilityRule），免费试用、优惠按名字引用。规则只读，不改数据。
type EligibilityRule func(ctx context.Context, q EligibilityQuery) (bool, error)
