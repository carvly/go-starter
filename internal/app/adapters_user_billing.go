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
	balances, err := a.billing.TopupBalances(ctx, userID)
	if err != nil || len(balances) == 0 {
		return nil, err
	}
	parts := make([]string, 0, len(balances))
	for _, key := range slices.Sorted(maps.Keys(balances)) {
		parts = append(parts, fmt.Sprintf("%s %d", key, balances[key]))
	}
	return []userdomain.DeletionBlocker{{
		Code:            deletionTopupBalance,
		Message:         "你还有未用完的充值余额（" + strings.Join(parts, "、") + "），注销后作废，不能退回",
		Acknowledgeable: true,
	}}, nil
}
