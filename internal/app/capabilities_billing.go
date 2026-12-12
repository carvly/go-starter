package app

import (
	"context"
	"errors"
	"time"

	"app.local/internal/modules/billing"
	userdomain "app.local/internal/modules/user/domain"
)

// 业务能力清单：会员分几级、叫什么，以及免费试用、优惠能选的资格条件。运营在后台「系统 › 业务能力」能看到它们和各自被
// 哪些商品、优惠、免费试用、兑换码批次用到。
//
// 这个文件属于业务项目：starter 预置了两级会员和几条资格条件，按你的产品修改、删除或替换。级别从 1 连续编号，最多 3 级，
// Title 是运营和用户看到的名称；资格条件的 Name 是代码里用的名字（小写字母、数字、下划线），Title 是运营看到的名称。
// 改了要重新发版，后台下拉里才会出现。写错（级别不连续、缺名称、条件重复）时服务启动直接报错。完整说明见
// internal/modules/billing/docs/billing.md 的"业务模块怎么接入"。
//
// 什么时候要改这里：
//   - 会员分几级、叫什么：改下面的 SetLevels。业务代码用 Level(ctx, userID) 拿当前级别，按自己的产品规则判断（level >= 2）。
//   - 免费试用、优惠要限定"新用户"这类人：改下面预置的条件，或加一行 AddEligibilityRule 写判断函数。
func registerBillingCapabilities(b *billing.Module, users *userdomain.Service) {
	b.SetLevels(billing.Level{Level: 1, Title: "基础版"}, billing.Level{Level: 2, Title: "专业版"})

	// 资格条件：运营在免费试用、优惠上勾选，勾了的都满足才算。判断函数只读，用 billing、user 公开的事实组合出业务口径；
	// 口径不合适就改这里（天数等），不用的删掉。免费试用本身只给现在没有会员、没有订阅、没领过的用户；只给没付过费的人
	// 试用，在试用上勾选 never_paid。
	b.AddEligibilityRule(billing.Definition{
		Name: "never_paid", Title: "从没付过款的用户",
		Description: "没有一笔付款成功的订单，退款了也算付过；兑换码、免费试用、后台发放不算付款。用于首单优惠、只给没付过费的人试用。",
	}, neverPaid(b.Service))
	b.AddEligibilityRule(billing.Definition{
		Name: "lapsed_member", Title: "付过款、现在不是会员的用户",
		Description: "付款成功过，当前没有会员。用于老用户召回优惠。",
	}, lapsedMember(b.Service, b.Service))
	b.AddEligibilityRule(billing.Definition{
		Name: "new_user", Title: "注册 7 天内的新用户",
		Description: "按账号注册时间算，满 7 天后不再满足。用于新人优惠、新人试用。",
	}, signedUpWithin(users, 7*24*time.Hour, time.Now))
}

type paymentHistory interface {
	HasPaid(ctx context.Context, userID string) (bool, error)
}

type memberLevels interface {
	Level(ctx context.Context, userID string) (int, error)
}

type signups interface {
	SignedUpAt(ctx context.Context, userID string) (time.Time, error)
}

func neverPaid(p paymentHistory) billing.EligibilityRule {
	return func(ctx context.Context, q billing.EligibilityQuery) (bool, error) {
		paid, err := p.HasPaid(ctx, q.UserID)
		return !paid, err
	}
}

func lapsedMember(p paymentHistory, m memberLevels) billing.EligibilityRule {
	return func(ctx context.Context, q billing.EligibilityQuery) (bool, error) {
		paid, err := p.HasPaid(ctx, q.UserID)
		if err != nil || !paid {
			return false, err
		}
		level, err := m.Level(ctx, q.UserID)
		return level == 0, err
	}
}

func signedUpWithin(s signups, d time.Duration, now func() time.Time) billing.EligibilityRule {
	return func(ctx context.Context, q billing.EligibilityQuery) (bool, error) {
		at, err := s.SignedUpAt(ctx, q.UserID)
		if errors.Is(err, userdomain.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return now().Sub(at) < d, nil
	}
}
