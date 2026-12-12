package postgres

// Tables 是本模块拥有的表：本模块的 SQL 只能读写这里登记的表，其它模块和 platform
// 不能读写它们。internal/archtest 解析这个声明来检查，所以必须是字符串字面量列表。
var Tables = []string{
	"products", "product_listings", "orders",
	"subscriptions", "subscription_revocations", "refunds", "payment_issues", "awards", "trials",
	"redeem_batches", "redeem_codes", "redeem_claims", "promotions", "promotion_redemptions", "channel_notifications",
	"membership_terms", "membership_segments", "membership_states", "membership_changes",
}
