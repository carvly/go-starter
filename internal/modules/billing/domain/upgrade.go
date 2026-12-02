package domain

import "time"

// OrderKind 是订单的类型。
type OrderKind string

const (
	OrderKindPurchase OrderKind = "purchase"
	// OrderKindUpgrade 是月卡升级补差价：金额是我方算出的差价，依赖记在 OrderUpgrade。
	OrderKindUpgrade OrderKind = "upgrade"
	// OrderKindRenewal 是同商品的商店订阅续费；首购和档位变化仍是 purchase。
	OrderKindRenewal OrderKind = "renewal"
)

// OrderUpgrade 是升级订单升级的一张卡，下单时快照。升级是叠加：原卡的时段和发放计划不动，升级订单按每张卡各插一段新档位
// 的时段、各建一条差额计划，都依附在这张卡上（CardID），随它收回、随它前移。
type OrderUpgrade struct {
	// OrderID 是升级订单。
	OrderID string
	// CardID 是被升级的那张卡（月卡订单）。
	CardID string
	// UpgradedID 是直接依赖的订单：这张卡本身，或卡上已有的更低一级的升级订单。它在这张卡上的时段被收回时，联动收回这一行。
	UpgradedID string
	// FromProductID 是被升级的档位商品：差价、额度差都相对它算。
	FromProductID string
	// WindowStart、WindowEnd 是这张卡的起止，Periods 是它的计费周期数：差价按每个周期的价差、剩余时长折算。
	WindowStart time.Time
	WindowEnd   time.Time
	Periods     int64
	// AmountCents 是这张卡分到的差价，这张卡被收回时按剩余时长折算退款。
	AmountCents int64
	CreatedAt   time.Time
}
