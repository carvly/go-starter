package billing

import "app.local/internal/modules/billing/jobs"

// EntitlementListener 由需要在权益变化时做事的模块实现（降级后把超出新档位的资源改成只读等）。事件携带的是变化后的
// 状态：实现按 (UserID, Type, Name) 记下处理过的最大 Version，不大于它的直接丢弃，所以必须幂等、不怕乱序。
type EntitlementListener = jobs.EntitlementListener

// AddEntitlementListener 在组合根完成模块构造后登记权益变化的监听方。billing_entitlement_changed 的 worker 逐个调用，
// 任一失败整体重试。river 一个任务类型只有一个 worker，所以多个模块关心同一个事件时由发布方编排，不各自注册 worker。
func (m *Module) AddEntitlementListener(l EntitlementListener) {
	m.listeners = append(m.listeners, l)
}
