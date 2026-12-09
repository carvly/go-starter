package httpapi

import (
	"github.com/labstack/echo/v5"

	"app.local/internal/modules/billing/httpapi/oapi"
)

// Middlewares 是 Register 需要的操作级中间件：Auth 是前台登录检查，由组合根注入；RedeemByUser、RedeemByIP 是兑换码的
// 按用户、按 IP 限流（防爆破）；CancelByUser 是取消订单的按用户限流（取消会同步调渠道），与兑换码各自计数。都由
// module.go 构造。
type Middlewares struct {
	Auth         echo.MiddlewareFunc
	RedeemByUser echo.MiddlewareFunc
	RedeemByIP   echo.MiddlewareFunc
	CancelByUser echo.MiddlewareFunc
}

// Register 挂载 api/openapi.yaml 中 tag=billing 的全部操作：渠道通知由渠道验签，其余都需要登录。
func Register(g *echo.Group, h *Handler, mw Middlewares) {
	oapi.RegisterHandlersWithOptions(g, h, oapi.RegisterHandlersOptions{
		OperationMiddlewares: map[string][]echo.MiddlewareFunc{
			"getBillingCatalog":        {mw.Auth},
			"createBillingOrder":       {mw.Auth},
			"listBillingOrders":        {mw.Auth},
			"getBillingOrder":          {mw.Auth},
			"cancelBillingOrder":       {mw.Auth, mw.CancelByUser},
			"submitBillingPurchase":    {mw.Auth},
			"listBillingSubscriptions": {mw.Auth},
			"getBillingSubscription":   {mw.Auth},
			"listBillingEntitlements":  {mw.Auth},
			"getBillingQuota":          {mw.Auth},
			"listBillingUsages":        {mw.Auth},
			"listBillingTrials":        {mw.Auth},
			"startBillingTrial":        {mw.Auth},
			// 先按 IP 限流（未登录的爆破也挡住），登录后再按用户限流。
			"redeemBillingCode": {mw.RedeemByIP, mw.Auth, mw.RedeemByUser},
		},
	})
}
