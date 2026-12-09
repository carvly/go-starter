package app

import "app.local/internal/modules/billing"

// 业务能力清单：产品里已经做好、可以拿来卖的能力。后台配置商品、优惠、用量计费时只能从这里列出的项里选，运营在
// 后台「系统 › 业务能力」能看到它们和各自被哪些商品、优惠用到。
//
// 这个文件属于业务项目：starter 只预置大多数产品都用得上的会员和积分，按你的产品修改。每一项的 Name 是代码里用的名字
// （小写字母、数字、下划线），Title 是运营看到的名称；改了要重新发版，后台下拉里才会出现。写错（缺名称、重复、计量项
// 引用了没登记的额度或档位组）时服务启动直接报错，说明是哪一项。完整说明见
// internal/modules/billing/docs/billing.md 的"业务登记的名字"。
//
// 什么时候要改这里：
//   - 会员分几级、叫什么：改下面的 plan。业务代码用 TierLevel(ctx, userID, "plan") 判断用户的级别。
//   - 额度叫什么、有几种：改下面的 credits。业务代码用 Available(ctx, userID, "credits") 查余额。
//   - 做了一个要付费才能用的功能：加一行 AddFeature，业务代码按 Entitlements 里的功能名判断开没开通。
//   - 某个功能要按用量扣额度：加一行 AddMeter，业务代码经组合根适配器上报用量（入队 billing 的 UsageRecorded），
//     运营在后台设置价格。
//   - 免费试用、优惠要限定"新用户"这类人：加一行 AddEligibilityRule，写判断函数。
//
// 业务代码用了这里没有的名字时，查询直接返回 billing 的 ErrUnregistered，提示来这里添加。
func registerBillingCapabilities(b *billing.Module) {
	b.AddTierGroup(billing.TierGroupDefinition{
		Definition: billing.Definition{Name: "plan", Title: "会员"},
		Levels:     []billing.TierLevelDefinition{{Level: 1, Title: "基础版"}, {Level: 2, Title: "专业版"}},
	})
	b.AddQuota(billing.Definition{Name: "credits", Title: "积分"})

	// 功能开关，例如：
	//   b.AddFeature(billing.Definition{Name: "export_pdf", Title: "导出 PDF", Description: "对话记录导出成 PDF"})
	//
	// 计量项（额度、档位组要先登记），例如每用 1000 token 扣多少积分、专业版是否另定价：
	//   b.AddMeter(billing.MeterDefinition{
	//       Definition: billing.Definition{Name: "chat_tokens", Title: "对话"},
	//       Unit:       "token", Quota: "credits", TierGroup: "plan",
	//   })
	//
	// 资格条件（购买资格、免费试用、优惠用），判断函数只读，需要别的模块的数据时在组合根适配器里取，例如：
	//   b.AddEligibilityRule(billing.Definition{Name: "new_user", Title: "注册 7 天内的新用户"}, newUserRule)
	// 免费试用默认只排除当前已是同级或更高级会员的用户；买过但已过期的用户也能领。要排除买过的用户，登记一条规则，在试用上勾选：
	//   b.AddEligibilityRule(billing.Definition{Name: "never_paid", Title: "没有付费买过会员"}, neverPaidRule)
}
