package domain

import (
	"context"
	"slices"
	"time"
)

// holds 报告这条订阅算不算“有订阅”：状态 active、grace 或 on_hold，没有删除（过期、撤销、退款的不算）。
func (s *Subscription) holds() bool {
	return s.DeletedAt == nil && (s.Status == SubscriptionActive || s.Status == SubscriptionGrace || s.Status == SubscriptionOnHold)
}

// standing 是判断函数的输入：用户现在的级别和订阅，全部只来自 billing 自己的事实（时长、时段、订阅），由同一份时间线
// 算出。用户发起的事（会员卡、兑换码、免费试用、订阅下单）在事务开头 LockUser 之后读它判断，再放置；商品列表、领取前的
// 展示在事务外读同一份。它不调资格规则（规则不能在事务里调用），试用和优惠的规则在事务前另外判断。
type standing struct {
	// level 是现在的级别；levelWithoutOwnSubscriptions 是不含本人订阅时段的现在的级别（订阅下单只看它）。
	level                        int
	levelWithoutOwnSubscriptions int
	ownActive, ownOnHold         bool
	familyActive, familyOnHold   bool
}

func (s *Service) standing(ctx context.Context, userID string, now time.Time) (standing, error) {
	subs, err := s.subscriptions.SubscriptionsByUser(ctx, userID)
	if err != nil {
		return standing{}, err
	}
	_, segs, err := s.currentTimeline(ctx, userID, now)
	if err != nil {
		return standing{}, err
	}
	var st standing
	own := map[string]bool{}
	for _, sub := range subs {
		family := sub.Ownership == OwnershipFamilyShared
		own[sub.ID] = !family
		if !sub.holds() {
			continue
		}
		onHold := sub.Status == SubscriptionOnHold
		if family {
			st.familyActive, st.familyOnHold = st.familyActive || !onHold, st.familyOnHold || onHold
		} else {
			st.ownActive, st.ownOnHold = st.ownActive || !onHold, st.ownOnHold || onHold
		}
	}
	st.level = levelAt(segs, now, s.maxLevel())
	others := slices.DeleteFunc(slices.Clone(segs), func(seg *Segment) bool {
		return seg.SourceType == SourceSubscription && own[seg.SourceID]
	})
	st.levelWithoutOwnSubscriptions = levelAt(others, now, s.maxLevel())
	return st, nil
}

// allowCard 判断会员卡、兑换码、免费试用（想要 level 级）能不能发起，按顺序：
//  1. 有本人购买的订阅 active 或 grace（不论是否自动续费）：订阅到期后再买，想换级别在商店的订阅里升级；
//  2. 有本人购买的订阅 on_hold：商店扣款失败，更新付款方式，或取消订阅后再买；
//  3. 有家庭共享的订阅 active 或 grace；4. 有家庭共享的订阅 on_hold；
//  5. 想要的级别低于现在的级别：等当前级别用完。
//
// 订阅期间不能买卡，堵住“关闭自动续费、买卡、再打开”的口子；on_hold 时用户没有会员，排在订阅后面的卡已经接上。
func (st standing) allowCard(level int) error {
	switch {
	case st.ownActive:
		return ErrSubscriptionActive
	case st.ownOnHold:
		return ErrSubscriptionOnHold
	case st.familyActive:
		return ErrSubscriptionFamilyShared
	case st.familyOnHold:
		return ErrSubscriptionFamilySharedOnHold
	case level < st.level:
		return ErrPlanChangeUnsupported
	}
	return nil
}

// allowSubscription 判断订阅下单（想要 level 级）：只有一条，想要的级别低于不含本人订阅的现在的级别时拒绝。本人已有订阅时
// 换级别是商店订阅组内的升降级（升级立即、降级下次续费），交给商店，不在这里判断。
func (st standing) allowSubscription(level int) error {
	if level < st.levelWithoutOwnSubscriptions {
		return ErrPlanChangeUnsupported
	}
	return nil
}

// allowTrial 判断免费试用：订阅的四种情况同会员卡；之后领过的是 trial_used，现在有会员的是 trial_unavailable（不论级别高低，
// 试用只给没有会员的用户，所以试用总是立即生效）。
func (st standing) allowTrial(claimed bool) error {
	switch {
	case st.ownActive:
		return ErrSubscriptionActive
	case st.ownOnHold:
		return ErrSubscriptionOnHold
	case st.familyActive:
		return ErrSubscriptionFamilyShared
	case st.familyOnHold:
		return ErrSubscriptionFamilySharedOnHold
	case claimed:
		return ErrTrialUsed
	case st.level > 0:
		return ErrTrialUnavailable
	}
	return nil
}
