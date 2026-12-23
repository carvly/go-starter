package postgres

import "app.local/internal/modules/billing/domain"

// pageLimit 是 cursor 分页条数的兜底（docs/agents/database.md 的"写 Repository"）：Service 已经规范过一次，这里防止不合法的值
// 让"多取一行"的下标越界。
func pageLimit(limit int) int {
	if limit <= 0 || limit > domain.MaxListLimit {
		return domain.DefaultListLimit
	}
	return limit
}
