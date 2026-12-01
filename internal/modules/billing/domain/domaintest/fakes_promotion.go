package domaintest

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
)

// ---- PromotionRepository ----

func clonePromotion(v *domain.Promotion) *domain.Promotion {
	c := clone(v)
	c.ProductIDs = slices.Clone(v.ProductIDs)
	c.Discount.Amounts = maps.Clone(v.Discount.Amounts)
	if v.Bonus != nil {
		c.Bonus = clone(v.Bonus)
	}
	c.Conditions.Platforms = slices.Clone(v.Conditions.Platforms)
	c.Conditions.Regions = slices.Clone(v.Conditions.Regions)
	c.Conditions.UserIDs = slices.Clone(v.Conditions.UserIDs)
	c.Conditions.Rules = slices.Clone(v.Conditions.Rules)
	if v.Conditions.MinTier != nil {
		c.Conditions.MinTier = clone(v.Conditions.MinTier)
	}
	return c
}

func (f *Store) promotionCodeTaken(v *domain.Promotion) bool {
	for _, p := range f.promotions {
		if p.ID != v.ID && v.Code != "" && p.Code == v.Code {
			return true
		}
	}
	return false
}

func (f *Store) CreatePromotion(_ context.Context, v *domain.Promotion) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.promotionCodeTaken(v) {
		return domain.ErrPromotionCodeTaken
	}
	now := f.now()
	v.CreatedAt, v.UpdatedAt = now, now
	f.promotions[v.ID] = clonePromotion(v)
	return nil
}

func (f *Store) UpdatePromotion(_ context.Context, v *domain.Promotion) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, ok := f.promotions[v.ID]
	if !ok {
		return domain.ErrPromotionNotFound
	}
	if cur.Version != v.Version {
		return domain.ErrPromotionConflict
	}
	if f.promotionCodeTaken(v) {
		return domain.ErrPromotionCodeTaken
	}
	v.Version++
	v.Used, v.CreatedAt, v.UpdatedAt = cur.Used, cur.CreatedAt, f.now()
	f.promotions[v.ID] = clonePromotion(v)
	return nil
}

func (f *Store) GetPromotion(_ context.Context, id string) (*domain.Promotion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.promotions[id]
	if !ok {
		return nil, domain.ErrPromotionNotFound
	}
	return clonePromotion(v), nil
}

func (f *Store) PromotionByCode(_ context.Context, code string) (*domain.Promotion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.promotions {
		if code != "" && p.Code == code {
			return clonePromotion(p), nil
		}
	}
	return nil, domain.ErrPromotionNotFound
}

func (f *Store) sortedPromotions(keep func(*domain.Promotion) bool, desc bool) []*domain.Promotion {
	out := []*domain.Promotion{}
	for _, p := range f.promotions {
		if keep(p) {
			out = append(out, clonePromotion(p))
		}
	}
	slices.SortFunc(out, func(a, b *domain.Promotion) int {
		c := cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
		if desc {
			return -c
		}
		return c
	})
	return out
}

func (f *Store) AutoPromotions(context.Context) ([]*domain.Promotion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sortedPromotions(func(p *domain.Promotion) bool { return p.Status == domain.PromotionActive && p.Code == "" }, false), nil
}

func (f *Store) ListPromotions(_ context.Context, filter domain.PromotionFilter, p page.Request) (page.Result[*domain.Promotion], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := f.sortedPromotions(func(v *domain.Promotion) bool {
		if len(filter.Status) > 0 && !slices.Contains(filter.Status, v.Status) {
			return false
		}
		return filter.HasCode == nil || *filter.HasCode == (v.Code != "")
	}, true)
	return resultPage(items, p), nil
}

func (f *Store) UsedPromotions(_ context.Context, userID string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for _, r := range f.redemptions {
		if r.UserID == userID && r.Status != domain.RedemptionReleased {
			out = append(out, r.PromotionID)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// holding 报告这个用户在每人一次的优惠上是否占用着（除了 except 这笔订单）。
func (f *Store) holding(promotionID, userID, except string) bool {
	for _, r := range f.redemptions {
		if r.OrderID != except && r.PromotionID == promotionID && r.UserID == userID && r.OncePerUser && r.Status != domain.RedemptionReleased {
			return true
		}
	}
	return false
}

func (f *Store) ReservePromotion(_ context.Context, r *domain.Redemption, totalLimit int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.promotions[r.PromotionID]
	if !ok {
		return domain.ErrPromotionNotFound
	}
	if totalLimit > 0 && p.Used >= totalLimit {
		return domain.ErrPromotionExhausted
	}
	if r.OncePerUser && f.holding(r.PromotionID, r.UserID, r.OrderID) {
		return domain.ErrPromotionUsed
	}
	p.Used++
	r.CreatedAt = f.now()
	f.redemptions[r.OrderID] = cloneRedemption(r)
	return nil
}

func (f *Store) ReleaseRedemption(_ context.Context, orderID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.redemptions[orderID]
	if !ok || r.Status != domain.RedemptionReserved {
		return nil
	}
	r.Status = domain.RedemptionReleased
	f.promotions[r.PromotionID].Used--
	return nil
}

func (f *Store) ConsumeRedemption(_ context.Context, orderID string) (*domain.Redemption, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.redemptions[orderID]
	if !ok || r.Status == domain.RedemptionConsumed {
		return nil, nil
	}
	if r.Status == domain.RedemptionReleased {
		if r.OncePerUser && f.holding(r.PromotionID, r.UserID, orderID) {
			return nil, nil
		}
		f.promotions[r.PromotionID].Used++
	}
	r.Status = domain.RedemptionConsumed
	return cloneRedemption(r), nil
}

func cloneRedemption(r *domain.Redemption) *domain.Redemption {
	c := clone(r)
	if r.Bonus != nil {
		c.Bonus = clone(r.Bonus)
	}
	return c
}

// Redemptions 是全部优惠占用，测试检查用。
func (f *Store) Redemptions() []*domain.Redemption {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.Redemption{}
	for _, r := range f.redemptions {
		out = append(out, cloneRedemption(r))
	}
	return out
}
