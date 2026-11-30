package user

import (
	"context"

	"app.local/internal/modules/user/domain"
)

// DataCleaner 由持有前台用户数据的模块实现，必须幂等。
type DataCleaner interface {
	DeleteUserData(ctx context.Context, userID string) error
}

// AddDataCleaner 在组合根完成模块构造后登记注销清理器。
func (m *Module) AddDataCleaner(c DataCleaner) {
	m.dataCleaners = append(m.dataCleaners, c)
}

// DeletionGuard 由需要在注销前提醒用户的模块实现（经组合根适配器），见 domain.DeletionGuard。
type DeletionGuard = domain.DeletionGuard

// AddDeletionGuard 在组合根完成模块构造后登记注销前置检查。
func (m *Module) AddDeletionGuard(g DeletionGuard) {
	m.Service.AddDeletionGuard(g)
}
