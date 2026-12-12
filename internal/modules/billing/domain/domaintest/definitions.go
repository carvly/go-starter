package domaintest

import "app.local/internal/modules/billing/domain"

// Levels 是测试用的三个会员级别。
var Levels = []domain.Level{{Level: 1, Title: "专业版"}, {Level: 2, Title: "旗舰版"}, {Level: 3, Title: "至尊版"}}

// Define 登记测试数据里用到的会员级别：后台配置和放置只认登记过的级别。已经登记过（如组合根的业务能力清单）时沿用。
func Define(s *domain.Service) {
	if len(s.Definitions().Levels) == 0 {
		s.SetLevels(Levels...)
	}
}
