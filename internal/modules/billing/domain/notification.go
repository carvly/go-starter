package domain

import "time"

// NotificationStatus 是收件箱里一条通知的处理状态。
type NotificationStatus string

const (
	// NotificationPending 是待处理：已验签入库，入队等 worker 对齐。
	NotificationPending NotificationStatus = "pending"
	// NotificationDone 是已对齐，保留 notificationRetention 后清理。
	NotificationDone NotificationStatus = "done"
	// NotificationFailed 是需要人工处理：金额不符、重复支付，或超过 orphanTimeout 仍找不到订单。
	NotificationFailed NotificationStatus = "failed"
	// NotificationUnclaimed 是商店通知先到、还没有账号可以认领；不做 orphan 重试。
	NotificationUnclaimed NotificationStatus = "unclaimed"
)

// ChannelNotification 是收件箱里的一条渠道通知：验签通过后先落库再应答，worker 按它与本地状态对齐。
type ChannelNotification struct {
	ID           string
	Channel      string
	Notification Notification
	Status       NotificationStatus
	// Error 是进入 failed 的原因，给人看。
	Error       string
	ReceivedAt  time.Time
	ProcessedAt *time.Time
}
