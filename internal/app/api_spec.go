package app

import (
	"errors"
	"fmt"
	"sync"

	"app.local/api"
	"app.local/internal/platform/apispec"
)

// parseAPIOperations 解析内嵌的 api/openapi.yaml（路由模板 → 门槛），只解析一次。解析会检查门槛写法（角色名、不能和 {}
// 并存……），CI 由 TestOpenAPISpec_AccessDeclarations 先拦住。
var parseAPIOperations = sync.OnceValues(func() ([]apispec.APIOperation, error) {
	ops, err := apispec.ParseAPIOperations(api.OpenAPISpec)
	if err != nil {
		return nil, fmt.Errorf("app: embedded api/openapi.yaml: %w", err)
	}
	return ops, nil
})

// apiOperations 是前台操作，交给前台 server：注册的业务路由都要在里面，声明了门槛的操作由 server 装上检查。解析错误
// 处理同 adminOperations。
func apiOperations() []apispec.APIOperation {
	ops, err := parseAPIOperations()
	if err != nil {
		panic(err)
	}
	return ops
}

// checkEmbeddedSpecs 在启动时解析两份内嵌 spec，写错时返回错误、进程拒绝启动；之后 adminOperations、apiOperations 取
// 已经解析好的结果。
func checkEmbeddedSpecs() error {
	_, adminErr := parseAdminOperations()
	_, apiErr := parseAPIOperations()
	return errors.Join(adminErr, apiErr)
}
