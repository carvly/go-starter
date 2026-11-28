package httpapi

import (
	"github.com/labstack/echo/v5"

	"app.local/internal/modules/billing/httpapi/oapi"
)

// Middlewares 是 Register 需要的操作级中间件：Auth 是前台登录检查，由组合根注入。
type Middlewares struct {
	Auth echo.MiddlewareFunc
}

// Register 挂载 api/openapi.yaml 中 tag=billing 的全部操作：渠道通知由渠道验签，其余都需要登录。
func Register(g *echo.Group, h *Handler, mw Middlewares) {
	oapi.RegisterHandlersWithOptions(g, h, oapi.RegisterHandlersOptions{
		OperationMiddlewares: map[string][]echo.MiddlewareFunc{
			"getBillingCatalog":       {mw.Auth},
			"createBillingOrder":      {mw.Auth},
			"listBillingOrders":       {mw.Auth},
			"getBillingOrder":         {mw.Auth},
			"listBillingEntitlements": {mw.Auth},
			"getBillingQuota":         {mw.Auth},
			"listBillingUsages":       {mw.Auth},
		},
	})
}
