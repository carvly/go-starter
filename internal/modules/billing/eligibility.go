package billing

import "app.local/internal/modules/billing/domain"

// EligibilityRule 是业务的资格规则（新用户、注册多久以内等），商品的免费试用和优惠按名字引用，见 domain.EligibilityRule。
type EligibilityRule = domain.EligibilityRule

// EligibilityQuery 是资格规则判断的对象。
type EligibilityQuery = domain.EligibilityQuery

// AddEligibilityRule 在组合根完成模块构造后按名字登记资格规则，必须在服务开始处理请求前登记完；同名重复登记 panic。
func (m *Module) AddEligibilityRule(name string, rule EligibilityRule) {
	m.Service.AddEligibilityRule(name, rule)
}
