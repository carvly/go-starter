package domain

import (
	"context"
	"errors"
	"slices"
)

// CreateTrial 新建免费试用（后台）。档位组由内容商品推出。
func (s *Service) CreateTrial(ctx context.Context, t *Trial) error {
	t.ID, t.Version = newID(), 1
	if err := s.prepareTrial(ctx, t, ""); err != nil {
		return err
	}
	return s.trials.CreateTrial(ctx, t)
}

// UpdateTrial 修改免费试用（后台），t.Version 是读到的版本。可以换内容商品，但只能换成同一档位组的：每人一次按档位组算，
// 换了档位组就成了另一份试用。已领取的按领取时的商品和时长，不受修改影响。
func (s *Service) UpdateTrial(ctx context.Context, t *Trial) error {
	cur, err := s.trials.GetTrial(ctx, t.ID)
	if err != nil {
		return err
	}
	if err := s.prepareTrial(ctx, t, cur.TierGroup); err != nil {
		return err
	}
	return s.trials.UpdateTrial(ctx, t)
}

func (s *Service) GetTrial(ctx context.Context, id string) (*Trial, error) {
	return s.trials.GetTrial(ctx, id)
}

// Trials 是全部免费试用（后台），按创建时间排序。
func (s *Service) Trials(ctx context.Context) ([]*Trial, error) {
	return s.trials.AllTrials(ctx)
}

// TrialClaims 是每份试用的领取人数（含已收回的），没人领的不出现。
func (s *Service) TrialClaims(ctx context.Context, trialIDs []string) (map[string]int64, error) {
	return s.awards.TrialClaims(ctx, trialIDs)
}

// TrialContents 是这些试用的内容商品（后台列表显示级别、名称和是否停售），商品 ID → 商品。按去重后的 ID 一次读出，不受
// 试用份数限制：试用不能删除，停用的会一直留着。
func (s *Service) TrialContents(ctx context.Context, trials []*Trial) (map[string]*Product, error) {
	ids := trialProductIDs(trials)
	slices.Sort(ids)
	products, err := s.catalog.ProductsByIDs(ctx, slices.Compact(ids))
	if err != nil {
		return nil, err
	}
	out := make(map[string]*Product, len(products))
	for _, p := range products {
		out[p.ID] = p
	}
	return out, nil
}

// prepareTrial 规范化并校验试用：字段合法，内容商品存在、是订阅或月卡、不是草稿（草稿还能改权益），group 非空时商品必须
// 属于这个档位组；引用的资格规则都已登记。通过后按商品写入 TierGroup。
func (s *Service) prepareTrial(ctx context.Context, t *Trial, group string) error {
	t.normalize()
	if err := t.validate(); err != nil {
		return err
	}
	id, ok := normalizeUUID(t.ProductID)
	if !ok {
		return invalidTrial("试用内容的商品不存在")
	}
	p, err := s.catalog.GetProduct(ctx, id)
	if errors.Is(err, ErrProductNotFound) {
		return invalidTrial("试用内容的商品不存在")
	}
	if err != nil {
		return err
	}
	g, _, hasTier := p.Tier()
	switch {
	case !p.Kind.timed() || !hasTier:
		return invalidTrial("试用内容只能是订阅或月卡")
	case p.Status == ProductDraft:
		return invalidTrial("试用内容不能是草稿商品，请先发布")
	case group != "" && g != group:
		return invalidTrial("只能换成同一档位组的商品；要试用别的档位组请新建一份试用")
	}
	if err := s.requireConditions(t.Conditions); err != nil {
		return invalidTrial(err.Error())
	}
	t.ProductID, t.TierGroup = id, g
	return nil
}

// AvailableTrials 是用户现在能领的免费试用，按档位组排序。判断与 StartTrial 相同（trialEligible 加"试用过"），列出来的
// 点了就能领到，除非两次请求之间状态变了。
func (s *Service) AvailableTrials(ctx context.Context, userID string, client ClientContext) ([]TrialOffer, error) {
	trials, err := s.trials.ActiveTrials(ctx)
	if err != nil || len(trials) == 0 {
		return []TrialOffer{}, err
	}
	trialed, err := s.awards.TrialGroups(ctx, userID)
	if err != nil {
		return nil, err
	}
	products, err := s.catalog.ProductsByIDs(ctx, trialProductIDs(trials))
	if err != nil {
		return nil, err
	}
	byID := map[string]*Product{}
	for _, p := range products {
		byID[p.ID] = p
	}
	held, err := s.holdings(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := []TrialOffer{}
	for _, t := range trials {
		p := byID[t.ProductID]
		if p == nil || slices.Contains(trialed, t.TierGroup) {
			continue
		}
		ok, err := s.trialEligible(ctx, userID, t, p, client, held)
		if err != nil {
			return nil, err
		}
		if ok {
			_, level, _ := p.Tier()
			out = append(out, TrialOffer{Trial: t, Product: p, Level: level})
		}
	}
	return out, nil
}

// trialAttempts 是领取时试用被并发修改、要按新内容重新判断条件的最多次数；后台连续改到用完时按不能领处理。
const trialAttempts = 3

// errTrialChanged 是开事务前判断条件用的试用和锁住的不是同一版本，要按新版本重新判断。
var errTrialChanged = errors.New("billing: trial changed while claiming")

// StartTrial 给用户领取档位组的免费试用：按试用的内容商品发放试用时长，接在同档位已有的时长之后。
//
// 业务规则可能读别的模块，不能在事务里调用（eligible），所以分两段：先在事务外读出启用的试用、判断全部条件；再在事务里先锁
// 用户（同一用户的入账、领取串行），对试用加共享锁重读，版本和判断条件时的一致才发放，变了就按新版本重新判断。"试用过"、
// 当前档位这些 billing 自己的事实在锁里重新判断；业务规则的结果是开事务前的，和并发的付款之间有窗口（例如刚付款的用户
// 同时领到试用），规则本身就只是展示和领取的门槛。后台修改或停用试用要等领取提交，所以停用提交之后不会再有领取成功；领取在
// 修改之前持锁的，按修改前的内容发放（授予记下了商品和时长）。同一档位组每人一次由唯一索引保证，并发领取只成功一次。
func (s *Service) StartTrial(ctx context.Context, userID, tierGroup string, client ClientContext) (*Award, error) {
	for range trialAttempts {
		a, err := s.startTrial(ctx, userID, tierGroup, client)
		if !errors.Is(err, errTrialChanged) {
			return a, err
		}
	}
	return nil, ErrTrialUnavailable
}

func (s *Service) startTrial(ctx context.Context, userID, tierGroup string, client ClientContext) (*Award, error) {
	checked, err := s.activeTrial(ctx, tierGroup)
	if err != nil {
		return nil, err
	}
	if err := s.notTrialed(ctx, userID, tierGroup); err != nil {
		return nil, err
	}
	p, err := s.catalog.GetProduct(ctx, checked.ProductID)
	if err != nil {
		return nil, err
	}
	held, err := s.holdings(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !trialFits(checked, p, held) {
		return nil, ErrTrialUnavailable
	}
	ok, err := s.satisfied(ctx, checked.Conditions, trialQuery(userID, checked, client), held)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrTrialUnavailable
	}
	var a *Award
	err = s.uow.Run(ctx, func(ctx context.Context) error {
		if err := s.entitlements.LockUser(ctx, userID); err != nil {
			return err
		}
		t, err := s.trials.LockActiveTrial(ctx, tierGroup)
		if errors.Is(err, ErrTrialNotFound) {
			return ErrTrialUnavailable
		}
		if err != nil {
			return err
		}
		if t.ID != checked.ID || t.Version != checked.Version {
			return errTrialChanged
		}
		if err := s.notTrialed(ctx, userID, t.TierGroup); err != nil {
			return err
		}
		held, err := s.holdings(ctx, userID)
		if err != nil {
			return err
		}
		if !trialFits(t, p, held) {
			return ErrTrialUnavailable
		}
		a = &Award{
			ID: newID(), UserID: userID, Source: AwardTrial, SourceRef: t.ID, ProductID: p.ID, Quantity: 1,
			Duration: t.Duration, TierGroup: t.TierGroup,
		}
		return s.award(ctx, a, p)
	})
	if err != nil {
		return nil, err
	}
	return a, nil
}

// notTrialed 在用户已经领过档位组的试用时返回 ErrTrialUsed。
func (s *Service) notTrialed(ctx context.Context, userID, tierGroup string) error {
	trialed, err := s.awards.TrialGroups(ctx, userID)
	if err != nil {
		return err
	}
	if slices.Contains(trialed, tierGroup) {
		return ErrTrialUsed
	}
	return nil
}

// activeTrial 是档位组启用的试用（不加锁），没有时返回 ErrTrialUnavailable。
func (s *Service) activeTrial(ctx context.Context, tierGroup string) (*Trial, error) {
	trials, err := s.trials.ActiveTrials(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range trials {
		if t.TierGroup == tierGroup {
			return t, nil
		}
	}
	return nil, ErrTrialUnavailable
}

// trialEligible 报告用户能不能领试用 t（不含"试用过"，调用方另查）：trialFits，并且条件都满足。
func (s *Service) trialEligible(ctx context.Context, userID string, t *Trial, p *Product, client ClientContext, h *holdings) (bool, error) {
	if !trialFits(t, p, h) {
		return false, nil
	}
	return s.satisfied(ctx, t.Conditions, trialQuery(userID, t, client), h)
}

// trialFits 是试用 t 本身能发给这个用户：内容商品是档位商品、不是草稿，用户当前级别低于它（试用低档位会被盖住）。商品归档
// 只是停止售卖，不影响试用。
func trialFits(t *Trial, p *Product, h *holdings) bool {
	_, level, ok := p.Tier()
	return ok && p.Status != ProductDraft && h.tiers[t.TierGroup].Level < level
}

func trialQuery(userID string, t *Trial, client ClientContext) EligibilityQuery {
	return EligibilityQuery{UserID: userID, ProductID: t.ProductID, TrialID: t.ID, Client: client}
}
