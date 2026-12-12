package billing

import (
	"context"

	"app.local/internal/modules/billing/domain"
)

// 业务在代码里用到的会员级别和资格规则由组合根在模块构造后登记，后台配置时只能从中选择，看到的是名称和说明。必须在服务
// 开始处理请求前登记完；登记错误（级别不从 1 连续、多于 3 个、缺名称，规则同名重复）panic。

// Level 是会员的一级：Level 越大级别越高，从 1 连续编号。
type Level = domain.Level

// Definition 是一个名字和后台展示给运营的名称、说明。
type Definition = domain.Definition

// EligibilityRule 是业务的资格规则（新用户、注册多久以内等），免费试用和优惠按名字引用，见 domain.EligibilityRule。
type EligibilityRule = domain.EligibilityRule

// EligibilityQuery 是资格规则判断的对象。
type EligibilityQuery = domain.EligibilityQuery

// SetLevels 登记会员的 1 到 3 个级别和名称，业务按级别数字判断（Level）。只能登记一次。
func (m *Module) SetLevels(levels ...Level) { m.Service.SetLevels(levels...) }

// AddEligibilityRule 登记一条资格规则。
func (m *Module) AddEligibilityRule(d Definition, rule EligibilityRule) {
	m.Service.AddEligibilityRule(d, rule)
}

// Level 是用户现在的会员级别，没有会员是 0。业务按自己的产品规则判断（level >= 2）。
func (m *Module) Level(ctx context.Context, userID string) (int, error) {
	return m.Service.Level(ctx, userID)
}
