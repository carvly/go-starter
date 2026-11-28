package postgres

import (
	"context"
	"fmt"

	"app.local/internal/platform/dbtx"
)

// requireTx 让加锁的方法（FOR UPDATE、advisory lock）在事务外调用时直接报错，而不是悄悄在自动提交里加一把立刻释放的锁。
// 每个加锁的方法都先调它。
func requireTx(ctx context.Context, h *dbtx.Handle) error {
	if _, err := h.ResolveTx(ctx); err != nil {
		return fmt.Errorf("postgres: lock outside a transaction: %w", err)
	}
	return nil
}
