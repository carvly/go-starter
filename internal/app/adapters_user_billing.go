package app

import (
	"context"

	billingdomain "app.local/internal/modules/billing/domain"
	userdomain "app.local/internal/modules/user/domain"
)

// userBilling 用 billing 实现 user 的注销前置检查：本人订阅仍在自动续费时阻止注销；还有没用完的付费会员卡时长时，要用户
// 确认放弃后才能注销。
type userBilling struct {
	billing *billingdomain.Service
}

// deletionMembershipRemaining 是"未用完的付费会员时长"这一事项的 code，客户端确认时原样传回。
const deletionMembershipRemaining = "billing_membership_remaining"

func (a userBilling) DeletionBlockers(ctx context.Context, userID string) ([]userdomain.DeletionBlocker, error) {
	var blockers []userdomain.DeletionBlocker
	code, err := a.billing.SubscriptionDeletionBlocker(ctx, userID)
	if err != nil {
		return nil, err
	}
	switch code {
	case "billing_active_subscription":
		blockers = append(blockers, userdomain.DeletionBlocker{Code: code, Message: "仍有自动续费订阅，请先在 App Store 取消后再注销", Acknowledgeable: false})
	case "billing_subscription_status_unknown":
		blockers = append(blockers, userdomain.DeletionBlocker{Code: code, Message: "暂时无法向 App Store 确认订阅状态，请稍后重试", Acknowledgeable: false})
	}
	remaining, err := a.billing.MembershipRemaining(ctx, userID)
	if err != nil {
		return nil, err
	}
	if remaining {
		blockers = append(blockers, userdomain.DeletionBlocker{
			Code: deletionMembershipRemaining, Message: "你还有未用完的付费会员时长（正在使用或排队中），注销后作废，不能退回", Acknowledgeable: true,
		})
	}
	return blockers, nil
}
