package app

import (
	"fmt"
	"sync"

	"app.local/api"
	"app.local/internal/platform/apispec"
)

// parseAdminOperations 解析内嵌的 api/admin.yaml（路由模板 → x-permission），只解析一次。
var parseAdminOperations = sync.OnceValues(func() ([]apispec.AdminOperation, error) {
	ops, err := apispec.ParseAdminOperations(api.AdminSpec)
	if err != nil {
		return nil, fmt.Errorf("app: embedded api/admin.yaml: %w", err)
	}
	return ops, nil
})

// adminOperations 是后台操作，交给提供后台鉴权的模块做权限映射。解析错误在启动时由 NewInfra（checkEmbeddedSpecs）返回，
// 到这里已经解析过；仍然失败只可能是绕过了 NewInfra（测试），直接 panic。
func adminOperations() []apispec.AdminOperation {
	ops, err := parseAdminOperations()
	if err != nil {
		panic(err)
	}
	return ops
}
