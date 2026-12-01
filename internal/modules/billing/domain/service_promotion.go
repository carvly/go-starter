package domain

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"app.local/internal/kit/page"
)

// CreatePromotion 新建优惠（后台）。
type PromotionFilter struct {
	Status  []PromotionStatus
	HasCode *bool
}

func (s *Service) CreatePromotion(ctx context.Context, p *Promotion) error {
	p.ID, p.Version, p.Used = newID(), 1, 0
	if p.Status == "" {
		p.Status = PromotionDisabled
	}
	if err := s.preparePromotion(ctx, p); err != nil {
		return err
	}
	return s.promotions.CreatePromotion(ctx, p)
}

// UpdatePromotion 修改优惠（后台），p.Version 是读到的版本。已下单的订单按下单时的金额，不受修改影响；Used 不能改。
func (s *Service) UpdatePromotion(ctx context.Context, p *Promotion) error {
	if err := s.preparePromotion(ctx, p); err != nil {
		return err
	}
	return s.promotions.UpdatePromotion(ctx, p)
}

func (s *Service) GetPromotion(ctx context.Context, id string) (*Promotion, error) {
	return s.promotions.GetPromotion(ctx, id)
}

func (s *Service) ListPromotions(ctx context.Context, f PromotionFilter, p page.Request) (page.Result[*Promotion], error) {
	return s.promotions.ListPromotions(ctx, f, p)
}

// preparePromotion 规范化并校验优惠：声明合法，适用的商品都存在，引用的资格规则都已登记。
func (s *Service) preparePromotion(ctx context.Context, p *Promotion) error {
	p.normalize()
	if err := p.validate(); err != nil {
		return err
	}
	products, err := s.catalog.ProductsByIDs(ctx, p.ProductIDs)
	if err != nil {
		return err
	}
	if len(products) != len(p.ProductIDs) {
		return invalidPromotion("适用的商品不存在")
	}
	if err := s.requireRules(p.Conditions.Rules); err != nil {
		return invalidPromotion(err.Error())
	}
	return nil
}

// PromotionQuote 是一个币种下适用的优惠：每件减多少。
type PromotionQuote struct {
	Promotion *Promotion
	UnitOff   int64
}

// applicable 报告用户此刻能不能在这个商品上用优惠 p（不含名额）：启用并在有效期、商品和声明式条件满足、每人一次的没有
// 用过，业务规则都通过。
func (s *Service) applicable(ctx context.Context, p *Promotion, userID string, product *Product, client ClientContext, h *holdings, now time.Time) (bool, error) {
	if !p.open(now) || !p.matches(userID, product.ID, client, h) {
		return false, nil
	}
	used, err := h.usedPromotions(ctx, s, userID)
	if err != nil || p.OncePerUser && used[p.ID] {
		return false, err
	}
	return s.eligible(ctx, p.Conditions.Rules, EligibilityQuery{UserID: userID, ProductID: product.ID, PromotionID: p.ID, Client: client})
}

// autoPromotionQuotes 是上架项每个币种下自动适用的优惠：减得最多的那个，一样多时取先建的。skip 里的币种不算（升级订单
// 不用优惠）。没有时返回 nil。
func (s *Service) autoPromotionQuotes(ctx context.Context, userID string, l *Listing, p *Product, client ClientContext, h *holdings, skip map[string]*UpgradeQuote, now time.Time) (map[string]*PromotionQuote, error) {
	autos, err := h.autoPromotions(ctx, s)
	if err != nil {
		return nil, err
	}
	var out map[string]*PromotionQuote
	for _, promo := range autos {
		if promo.exhausted() {
			continue
		}
		ok, err := s.applicable(ctx, promo, userID, p, client, h, now)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		for _, price := range l.Prices {
			if skip[price.Currency] != nil {
				continue
			}
			off := promo.Discount.unitOff(price)
			if off == 0 || out[price.Currency] != nil && out[price.Currency].UnitOff >= off {
				continue
			}
			if out == nil {
				out = map[string]*PromotionQuote{}
			}
			out[price.Currency] = &PromotionQuote{Promotion: promo, UnitOff: off}
		}
	}
	return out, nil
}

// codePromotion 是下单时输入的优惠码在这个价格上的优惠；码不存在、不适用或减不了钱时返回 ErrPromotionInvalid。
func (s *Service) codePromotion(ctx context.Context, userID, code string, p *Product, price Price, client ClientContext, h *holdings, now time.Time) (*PromotionQuote, error) {
	promo, err := s.promotions.PromotionByCode(ctx, code)
	if errors.Is(err, ErrPromotionNotFound) {
		return nil, ErrPromotionInvalid
	}
	if err != nil {
		return nil, err
	}
	used, err := h.usedPromotions(ctx, s, userID)
	if err != nil {
		return nil, err
	}
	if promo.OncePerUser && used[promo.ID] {
		return nil, ErrPromotionUsed
	}
	ok, err := s.applicable(ctx, promo, userID, p, client, h, now)
	if err != nil {
		return nil, err
	}
	off := promo.Discount.unitOff(price)
	if !ok || off == 0 {
		return nil, ErrPromotionInvalid
	}
	if promo.exhausted() {
		return nil, ErrPromotionExhausted
	}
	return &PromotionQuote{Promotion: promo, UnitOff: off}, nil
}

// redeemPromotion 在订单入账时核销它的优惠，并按下单时的快照发放优惠赠送的额度；同一用户的每人一次已经用在别的订单上时
// 不再核销、不发赠送（钱已经按优惠价收了，照常发放商品）。调用方已经 LockUser。
func (s *Service) redeemPromotion(ctx context.Context, o *Order) error {
	r, err := s.promotions.ConsumeRedemption(ctx, o.ID)
	if err != nil {
		return err
	}
	if r == nil {
		s.log().WarnContext(ctx, "billing: promotion not consumed on payment, the user already used it on another order",
			slog.String("order_id", o.ID), slog.String("promotion_id", o.PromotionID))
		return nil
	}
	bonus := r.Bonus
	if bonus == nil {
		return nil
	}
	now := s.now()
	b := &Bucket{
		ID: newID(), UserID: o.UserID, Key: bonus.Key, Kind: BucketBonus, SourceType: SourceOrder, SourceID: o.ID,
		Granted: bonus.Amount, Remaining: bonus.Amount, StartsAt: now,
	}
	if bonus.ValidFor != "" {
		d, err := ParsePeriod(bonus.ValidFor)
		if err != nil {
			return err
		}
		e := d.AddTo(now, 1, s.cfg.Location)
		b.ExpiresAt = &e
	}
	return s.addBucket(ctx, b)
}

// autoPromotions 是自动适用的优惠，一次请求里只读一次。
func (h *holdings) autoPromotions(ctx context.Context, s *Service) ([]*Promotion, error) {
	if h.autos == nil {
		autos, err := s.promotions.AutoPromotions(ctx)
		if err != nil {
			return nil, err
		}
		h.autos = slices.Clip(autos)
		if h.autos == nil {
			h.autos = []*Promotion{}
		}
	}
	return h.autos, nil
}

// usedPromotions 是用户占用着的优惠，一次请求里只读一次。
func (h *holdings) usedPromotions(ctx context.Context, s *Service, userID string) (map[string]bool, error) {
	if h.used == nil {
		ids, err := s.promotions.UsedPromotions(ctx, userID)
		if err != nil {
			return nil, err
		}
		h.used = map[string]bool{}
		for _, id := range ids {
			h.used[id] = true
		}
	}
	return h.used, nil
}
