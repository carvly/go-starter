package httpapi

import (
	"github.com/labstack/echo/v5"

	"app.local/internal/modules/file/httpapi/oapi"
)

// Middlewares 是 Register 需要的操作级中间件：Auth 是前台登录检查，由组合根注入；RateLimit 是按 IP 的限流，由
// module.go 构造（申请上传会签发凭证、确认会访问对象存储）。
type Middlewares struct {
	Auth      echo.MiddlewareFunc
	RateLimit echo.MiddlewareFunc
}

// Register 挂载 api/openapi.yaml 中 tag=file 的全部操作，都需要登录。
func Register(g *echo.Group, h *Handler, mw Middlewares) {
	oapi.RegisterHandlersWithOptions(g, h, oapi.RegisterHandlersOptions{
		OperationMiddlewares: map[string][]echo.MiddlewareFunc{
			"createFileUpload":   {mw.RateLimit, mw.Auth},
			"completeFileUpload": {mw.RateLimit, mw.Auth},
		},
	})
}
