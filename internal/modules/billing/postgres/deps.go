package postgres

import (
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/dbtx"
)

// Deps 是全部 Repository 和工作单元都接到 handle 上的 domain.Deps，其余字段（用户目录、发布方、渠道、配置）由调用方补上。
// module.go 和集成测试共用。
func Deps(handle *dbtx.Handle) domain.Deps {
	return domain.Deps{
		Catalog:       NewCatalogRepository(handle),
		Meters:        NewMeterRepository(handle),
		Orders:        NewOrderRepository(handle),
		Refunds:       NewRefundRepository(handle),
		Issues:        NewIssueRepository(handle),
		Awards:        NewAwardRepository(handle),
		Trials:        NewTrialRepository(handle),
		Redeem:        NewRedeemRepository(handle),
		Promotions:    NewPromotionRepository(handle),
		Notifications: NewChannelNotificationRepository(handle),
		Subscriptions: NewSubscriptionRepository(handle),
		Reclaims:      NewReclaimRepository(handle),
		Entitlements:  NewEntitlementRepository(handle),
		Quota:         NewQuotaRepository(handle),
		UserData:      NewUserDataStore(handle),
		UoW:           handle,
	}
}
