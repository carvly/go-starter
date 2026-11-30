package domain

// SourceType 是发放的来源，档位与功能时段、发放计划、额度桶共用这一组取值。每张表只用其中一部分：
//   - 时段、发放计划：order、award（订阅接入后还有 subscription）；
//   - 额度桶：周期额度是 allowance（指向发放它的计划），一次性的额度是产生它的来源 order、award。
type SourceType string

const (
	// SourceOrder 是一笔订单：月卡、加油包、充值、买断。
	SourceOrder SourceType = "order"
	// SourceAward 是不经支付的授予：免费试用、兑换码、运营发放、补偿。
	SourceAward SourceType = "award"
	// SourceAllowance 是发放计划，只作为周期额度桶的来源。
	SourceAllowance SourceType = "allowance"
	// SourceSubscription 是自动续费订阅，随第一个能卖订阅的渠道接入；这里先声明，chains 要排除它。
	SourceSubscription SourceType = "subscription"
)

// chains 报告这个来源的时段能不能和同级的时段首尾相接。订阅的时段由渠道的计费周期决定，不接在别的时段后面；其余的
// 非订阅时长（订单、授予）都接。用排除而不是列举，新加的非订阅来源不会漏掉。
func (t SourceType) chains() bool { return t != SourceSubscription }

// Source 是一次发放的来源。发放只读商品的 grants 和来源的件数、时长，不读金额和优惠：权益只由商品决定，所以订单、
// 不经支付的授予（以后还有订阅的计费周期）都走同一个发放函数。
type Source struct {
	Type   SourceType
	ID     string
	UserID string
	// Quantity 是件数：加油包、充值的件数，月卡是几个计费周期。
	Quantity int64
	// Duration 不为空时，订阅和月卡的时长按它算，不按商品的计费周期 × 件数（免费试用）。
	Duration string
}

func (o *Order) source() Source {
	return Source{Type: SourceOrder, ID: o.ID, UserID: o.UserID, Quantity: o.Quantity}
}
