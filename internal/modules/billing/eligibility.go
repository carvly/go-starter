package billing

import "app.local/internal/modules/billing/domain"

// 业务在代码里用到的名字（功能、额度、档位组、计量项、资格规则）由组合根在模块构造后登记，后台配置时只能从中选择，
// 看到的是名称和说明。必须在服务开始处理请求前登记完；同名重复登记、缺名称 panic。额度、档位组先于引用它们的计量项登记。
// 业务代码查询、估价时用了没登记的名字返回 domain.ErrUnregistered。

// Definition 是一个名字和后台展示给运营的名称、说明。
type Definition = domain.Definition

// TierGroupDefinition 是档位组和它的级别。
type TierGroupDefinition = domain.TierGroupDefinition

// TierLevelDefinition 是档位组里的一级。
type TierLevelDefinition = domain.TierLevelDefinition

// MeterDefinition 是计量项：上报数量的单位、扣哪种额度、按哪个档位组定专属价格。
type MeterDefinition = domain.MeterDefinition

// EligibilityRule 是业务的资格规则（新用户、注册多久以内等），商品的免费试用和优惠按名字引用，见 domain.EligibilityRule。
type EligibilityRule = domain.EligibilityRule

// EligibilityQuery 是资格规则判断的对象。
type EligibilityQuery = domain.EligibilityQuery

// AddFeature 登记一个功能开关，业务按名字判断用户有没有开通（Entitlements）。
func (m *Module) AddFeature(d Definition) { m.Service.AddFeature(d) }

// AddQuota 登记一种额度，业务按名字查余额（Available）。
func (m *Module) AddQuota(d Definition) { m.Service.AddQuota(d) }

// AddTierGroup 登记一个档位组和它的级别，业务按名字查用户的级别（TierLevel）。
func (m *Module) AddTierGroup(d TierGroupDefinition) { m.Service.AddTierGroup(d) }

// AddMeter 登记一个计量项，业务按名字上报用量、估价（Quote）；价格由运营在后台设置。
func (m *Module) AddMeter(d MeterDefinition) { m.Service.AddMeter(d) }

// AddEligibilityRule 登记一条资格规则。
func (m *Module) AddEligibilityRule(d Definition, rule EligibilityRule) {
	m.Service.AddEligibilityRule(d, rule)
}
