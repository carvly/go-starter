package app

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	billingdomain "app.local/internal/modules/billing/domain"
	userdomain "app.local/internal/modules/user/domain"
)

// userBilling 用 billing 实现 user 的注销前置检查：还有没用完的充值余额时，要用户确认放弃后才能注销。
type userBilling struct {
	billing *billingdomain.Service
}

// deletionTopupBalance 是"未用完的充值余额"这一事项的 code，客户端确认时原样传回。
const deletionTopupBalance = "billing_topup_balance"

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
	balances, err := a.billing.TopupBalances(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(balances) > 0 {
		parts := make([]string, 0, len(balances))
		for _, key := range slices.Sorted(maps.Keys(balances)) {
			parts = append(parts, fmt.Sprintf("%s %d", key, balances[key]))
		}
		blockers = append(blockers, userdomain.DeletionBlocker{
			Code: deletionTopupBalance, Message: "你还有未用完的充值余额（" + strings.Join(parts, "、") + "），注销后作废，不能退回", Acknowledgeable: true,
		})
	}
	return blockers, nil
}
