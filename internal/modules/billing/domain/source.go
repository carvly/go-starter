package domain

// SourceType 是会员时长的来源，时长、时段、变动记录共用这一组取值。
type SourceType string

const (
	// SourceOrder 是一笔会员卡订单。
	SourceOrder SourceType = "order"
	// SourceAward 是不经支付的授予：免费试用、兑换码、运营发放、补偿、业务发放。
	SourceAward SourceType = "award"
	// SourceSubscription 是自动续费订阅：只有时段（按渠道状态投影），没有时长。
	SourceSubscription SourceType = "subscription"
)
