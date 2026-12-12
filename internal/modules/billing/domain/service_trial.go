package domain

import (
	"context"
	"errors"
)

// GetTrial 读免费试用的设置（后台）；从没保存过时是未启用、版本 0 的设置。
func (s *Service) GetTrial(ctx context.Context) (*Trial, error) {
	return s.trials.GetTrial(ctx)
}

// SaveTrial 保存免费试用的设置（后台），t.Version 是读到的版本。已领取的按领取时的级别和时长，不受修改影响。
func (s *Service) SaveTrial(ctx context.Context, t *Trial) error {
	t.normalize()
	if err := t.validate(); err != nil {
		return err
	}
	if t.Enabled || t.Level != 0 {
		if err := s.requireLevel(t.Level); err != nil {
			return invalidTrial(err.Error())
		}
	}
	if err := s.requireConditions(t.Conditions); err != nil {
		return invalidTrial(err.Error())
	}
	return s.trials.SaveTrial(ctx, t)
}

// TrialClaims 是领过免费试用的人数（含已收回的）。
func (s *Service) TrialClaims(ctx context.Context) (int64, error) {
	return s.awards.TrialClaims(ctx)
}

// TrialOffer 是用户看到的免费试用：设置，以及现在能不能领、不能领的原因（ErrTrialUsed、ErrTrialUnavailable、
// ErrSubscriptionActive 等）。
type TrialOffer struct {
	Trial *Trial
	// Unavailable 为空表示现在能领。
	Unavailable error
}

// AvailableTrial 是用户现在能不能领免费试用：判断与 StartTrial 相同（判断函数加资格规则），能领的点了就能领到，除非两次
// 请求之间状态变了。没启用时 Unavailable 是 ErrTrialUnavailable。
func (s *Service) AvailableTrial(ctx context.Context, userID string, client ClientContext) (*TrialOffer, error) {
	t, err := s.trials.GetTrial(ctx)
	if err != nil {
		return nil, err
	}
	reason, err := s.trialIneligible(ctx, userID, t, client)
	if err != nil {
		return nil, err
	}
	return &TrialOffer{Trial: t, Unavailable: reason}, nil
}

// trialIneligible 在事务外判断用户能不能领 t：启用、判断函数（allowTrial）、资格规则。规则可能读别的模块，不能在事务里调用。
func (s *Service) trialIneligible(ctx context.Context, userID string, t *Trial, client ClientContext) (error, error) {
	if !t.Enabled {
		return ErrTrialUnavailable, nil
	}
	claimed, err := s.awards.TrialClaimed(ctx, userID)
	if err != nil {
		return nil, err
	}
	st, err := s.standing(ctx, userID, s.now())
	if err != nil {
		return nil, err
	}
	if reason := st.allowTrial(claimed); reason != nil {
		return reason, nil
	}
	ok, err := s.satisfied(ctx, t.Conditions, EligibilityQuery{UserID: userID, Trial: true, Client: client}, st.level)
	if err != nil || ok {
		return nil, err
	}
	return ErrTrialUnavailable, nil
}

// trialAttempts 是领取时设置被并发修改、要按新设置重新判断的最多次数；后台连续改到用完时按不能领处理。
const trialAttempts = 3

// errTrialChanged 是开事务前判断用的设置和锁住的不是同一版本，要按新版本重新判断。
var errTrialChanged = errors.New("billing: trial changed while claiming")

// StartTrial 给用户领取免费试用：立即生效（只给现在没有会员、没有订阅、没领过的用户，所以从不排队）。
//
// 资格规则可能读别的模块，不能在事务里调用，所以分两段：先在事务外读出设置、判断全部条件；再在事务里先锁用户（同一用户的
// 入账、领取、兑换串行），对设置加共享锁重读，版本和判断时的一致才发放，变了就按新版本重新判断。“有没有会员、有没有
// 订阅、领没领过”这些 billing 自己的事实在用户锁里用同一个判断函数重查；资格规则的结果是开事务前的。后台修改设置要等领取
// 提交；每人一次由唯一索引保证，并发领取只成功一次。
func (s *Service) StartTrial(ctx context.Context, userID string, client ClientContext) (*Award, error) {
	for range trialAttempts {
		a, err := s.startTrial(ctx, userID, client)
		if !errors.Is(err, errTrialChanged) {
			return a, err
		}
	}
	return nil, ErrTrialUnavailable
}

func (s *Service) startTrial(ctx context.Context, userID string, client ClientContext) (*Award, error) {
	checked, err := s.trials.GetTrial(ctx)
	if err != nil {
		return nil, err
	}
	reason, err := s.trialIneligible(ctx, userID, checked, client)
	if err != nil {
		return nil, err
	}
	if reason != nil {
		return nil, reason
	}
	var a *Award
	err = s.uow.Run(ctx, func(ctx context.Context) error {
		if err := s.memberships.LockUser(ctx, userID); err != nil {
			return err
		}
		t, err := s.trials.LockTrial(ctx)
		if err != nil {
			return err
		}
		if t.Version != checked.Version {
			return errTrialChanged
		}
		if !t.Enabled {
			return ErrTrialUnavailable
		}
		claimed, err := s.awards.TrialClaimed(ctx, userID)
		if err != nil {
			return err
		}
		now := s.now()
		st, err := s.standing(ctx, userID, now)
		if err != nil {
			return err
		}
		if err := st.allowTrial(claimed); err != nil {
			return err
		}
		a = &Award{ID: newID(), UserID: userID, Source: AwardTrial, Level: t.Level, Duration: t.Duration}
		return s.award(ctx, a, now)
	})
	if err != nil {
		return nil, err
	}
	return a, nil
}
