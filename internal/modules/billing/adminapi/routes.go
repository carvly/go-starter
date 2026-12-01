package adminapi

import (
	"github.com/labstack/echo/v5"

	"app.local/internal/modules/billing/adminapi/oapi"
)

// Register 挂载 api/admin.yaml 中 tag=billing 的全部操作；鉴权和操作日志由后台 server 统一处理。
func Register(g *echo.Group, h *Handler) {
	oapi.RegisterHandlers(g, h)
}
