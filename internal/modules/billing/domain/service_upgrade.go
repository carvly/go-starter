package domain

import (
	"context"
	"fmt"
	"time"

	"app.local/internal/modules/billing/events"
)

// 月卡升级补差价。升级是叠加，不改写：原卡的时段和发放计划不动，升级订单按被升级的每张卡各插一段新档位的时段（从支付
// 时刻到这张卡结束，还没开始的续卡取它自己的起止）、各建一条差额计划，都依附在这张卡上，有效级别取重叠时段的最高级。
// 所以每笔订单发出的权益都能按来源找到：退掉升级订单只截断它自己的时段，级别自然回到原档位；原卡被收回时联动收回依附
// 在它上面的升级（reclaimDependents）。

// UpgradeQuote 是一个币种下补差价的报价：总差价和每张卡分到的部分（下单时快照成 order_upgrades）。
type UpgradeQuote struct {
	Currency    string
	AmountCents int64
	Units       []OrderUpgrade
}

// upgradeUnit 是升级要升的一段：用户当前有效级别上的一张卡，或卡上已有的升级。
type upgradeUnit struct {
	card, upgraded, productID string
	start, end                time.Time
	periods                   int64
}

// upgradeUnits 是档位组当前有效级别上的全部时段（含还没开始的续卡），也就是升级作用的整段连续时长。卡本身的起止和周期数
// 取自时段和订单；卡上已有的升级取自它的 order_upgrades（差价按卡的整段折算）。订阅的时段不在其中（订阅的升级走渠道）。
func (s *Service) upgradeUnits(ctx context.Context, userID, group string, level int, h *holdings, now time.Time) ([]upgradeUnit, error) {
	if units, ok := h.units[group]; ok {
		return units, nil
	}
	segs, err := s.entitlements.Segments(ctx, userID, EntitlementTier, group)
	if err != nil {
		return nil, err
	}
	units := []upgradeUnit{}
	for _, seg := range segs {
		if seg.Level != level || seg.EndsAt == nil || !seg.EndsAt.After(now) || seg.SourceType != SourceOrder {
			continue
		}
		if seg.CardID == "" {
			o, err := s.orders.Get(ctx, seg.SourceID)
			if err != nil {
				return nil, err
			}
			units = append(units, upgradeUnit{card: seg.SourceID, upgraded: seg.SourceID, productID: seg.ProductID,
				start: seg.StartsAt, end: *seg.EndsAt, periods: o.Quantity})
			continue
		}
		rows, err := s.orders.Upgrades(ctx, seg.SourceID)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.CardID == seg.CardID {
				units = append(units, upgradeUnit{card: r.CardID, upgraded: seg.SourceID, productID: seg.ProductID,
					start: r.WindowStart, end: r.WindowEnd, periods: r.Periods})
			}
		}
	}
	h.units[group] = units
	return units, nil
}

// upgradeQuotes 算升级到 p 的补差价，按上架项的每个币种各一份。只在渠道能按任意金额收款（FlexibleAmount）时给出；每张卡的
// 旧商品和 p 的计费周期相同、同一个 key 的额度周期相同；旧商品在这个渠道、这个币种下有价格（取任一上架项，不要求还在卖）；
// 每张卡的差价 = (新价 − 旧价) × 这张卡的周期数 × 剩余时长 ÷ 这张卡的总时长，向上取整到分，新价不高于旧价、总差价低于
// 渠道的最低金额时这个币种没有报价。没有报价时返回 nil：按普通购买，新卡与当前档位并行。
func (s *Service) upgradeQuotes(ctx context.Context, userID string, l *Listing, p *Product, c Checkout, h *holdings, now time.Time) (map[string]*UpgradeQuote, error) {
	flexible, ok := c.(FlexibleAmount)
	if !ok {
		return nil, nil
	}
	group, _, _ := p.Tier()
	units, err := s.upgradeUnits(ctx, userID, group, h.tiers[group].Level, h, now)
	if err != nil || len(units) == 0 {
		return nil, err
	}
	from := map[string]*Product{}
	for _, u := range units {
		if _, ok := from[u.productID]; ok {
			continue
		}
		fp, err := s.catalog.GetProduct(ctx, u.productID)
		if err != nil {
			return nil, err
		}
		if !upgradable(fp, p) {
			return nil, nil
		}
		from[u.productID] = fp
	}
	quotes := map[string]*UpgradeQuote{}
	for _, price := range l.Prices {
		q, err := s.quote(ctx, units, from, l.Channel, price, now)
		if err != nil {
			return nil, err
		}
		if least := flexible.MinAmountCents(price.Currency); least > 0 && q != nil && q.AmountCents >= least {
			quotes[price.Currency] = q
		}
	}
	if len(quotes) == 0 {
		return nil, nil
	}
	return quotes, nil
}

func (s *Service) quote(ctx context.Context, units []upgradeUnit, from map[string]*Product, channel string, price Price, now time.Time) (*UpgradeQuote, error) {
	q := &UpgradeQuote{Currency: price.Currency}
	for _, u := range units {
		old, ok, err := s.listPrice(ctx, from[u.productID], channel, price.Currency)
		if err != nil || !ok {
			return nil, err
		}
		perPeriod := price.AmountCents - old
		diff, ok := multiply(perPeriod, u.periods)
		if perPeriod <= 0 || !ok {
			return nil, nil
		}
		remaining := u.end.Sub(maxTime(now, u.start)).Microseconds()
		amount := mulDivCeil(diff, remaining, u.end.Sub(u.start).Microseconds())
		q.Units = append(q.Units, OrderUpgrade{CardID: u.card, UpgradedID: u.upgraded, FromProductID: u.productID,
			WindowStart: u.start, WindowEnd: u.end, Periods: u.periods, AmountCents: amount})
		q.AmountCents += amount
	}
	return q, nil
}

// listPrice 是商品在这个渠道、这个币种下的标价：取它在这个渠道的任一上架项（按排序），不要求还在卖（下架后价格行仍在）。
func (s *Service) listPrice(ctx context.Context, p *Product, channel, currency string) (int64, bool, error) {
	ls, err := s.catalog.ListingsByProduct(ctx, p.ID)
	if err != nil {
		return 0, false, err
	}
	for _, l := range ls {
		if l.Channel != channel {
			continue
		}
		if pr, ok := l.Price(currency); ok {
			return pr.AmountCents, true, nil
		}
	}
	return 0, false, nil
}

// upgradable 报告能不能从 from 补差价升到 to：计费周期相同，两边都有的周期额度 key 的额度周期相同（月卡不支持换周期）。
func upgradable(from, to *Product) bool {
	if from.Period != to.Period {
		return false
	}
	for _, g := range to.Grants {
		if f := from.perGrant(g.Key); g.Per != "" && f != nil && f.Per != g.Per {
			return false
		}
	}
	return true
}

// perGrant 是商品上这个 key 的周期额度 grant，没有时为 nil。
func (p *Product) perGrant(key string) *Grant {
	for i, g := range p.Grants {
		if g.Type == GrantQuota && g.Per != "" && g.Key == key {
			return &p.Grants[i]
		}
	}
	return nil
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// upgradeBlocked 报告升级订单入账时还能不能发放：每张卡上它直接依赖的那一段仍然存在、结束时间与快照相同（卡被收回或
// 截断后不同），并且用户当前的有效级别仍低于升级的目标。不能发放时返回原因。
func (s *Service) upgradeBlocked(ctx context.Context, o *Order, p *Product, rows []OrderUpgrade, now time.Time) (string, error) {
	group, level, _ := p.Tier()
	cur, err := s.TierLevel(ctx, o.UserID, group)
	if err != nil {
		return "", err
	}
	if cur >= level {
		return fmt.Sprintf("current level %d is not below the upgrade target %d", cur, level), nil
	}
	for _, r := range rows {
		segs, err := s.entitlements.SegmentsBySource(ctx, SourceOrder, r.UpgradedID)
		if err != nil {
			return "", err
		}
		card := r.CardID
		if r.UpgradedID == r.CardID {
			card = ""
		}
		valid := false
		for _, seg := range segs {
			if seg.Type == EntitlementTier && seg.CardID == card && seg.EndsAt != nil && seg.EndsAt.Equal(r.WindowEnd) && seg.EndsAt.After(now) {
				valid = true
			}
		}
		if !valid {
			return fmt.Sprintf("card %s (via order %s) is no longer what the upgrade was priced on", r.CardID, r.UpgradedID), nil
		}
	}
	return "", nil
}

// fulfillUpgrade 按下单时的快照给升级订单发放：每张卡插一段新档位（和新商品的功能开关）的时段，从支付时刻（还没开始的卡
// 取它自己的开始）到快照的结束，再建差额计划。必须在把订单改为 paid 的同一个事务里调用，调用方已经校验过 upgradeBlocked。
func (s *Service) fulfillUpgrade(ctx context.Context, o *Order, p *Product, rows []OrderUpgrade) error {
	now := s.now()
	if err := s.entitlements.LockUser(ctx, o.UserID); err != nil {
		return err
	}
	src := o.source()
	for _, r := range rows {
		if err := s.placeOverlay(ctx, src, p, r.CardID, r.FromProductID, maxTime(now, r.WindowStart), r.WindowStart, r.WindowEnd, now); err != nil {
			return err
		}
	}
	return s.refreshEntitlements(ctx, o.UserID, entitlementKeys(p), events.ReasonPurchase)
}

// placeOverlay 在一张卡上插入升级的时段 [start, end) 和差额计划（锚点与这张卡相同）。入账和卡前移时的重排共用。
func (s *Service) placeOverlay(ctx context.Context, src Source, p *Product, cardID, fromProductID string, start, anchor, end, now time.Time) error {
	for _, g := range p.Grants {
		var err error
		switch g.Type {
		case GrantTier:
			err = s.insertSegment(ctx, src, p, cardID, EntitlementTier, g.Group, g.Level, start, &end)
		case GrantFeature:
			err = s.insertSegment(ctx, src, p, cardID, EntitlementFeature, g.Key, 1, start, &end)
		}
		if err != nil {
			return err
		}
	}
	from, err := s.catalog.GetProduct(ctx, fromProductID)
	if err != nil {
		return err
	}
	for _, g := range p.Grants {
		if g.Type != GrantQuota || g.Per == "" {
			continue
		}
		diff := g.Amount
		if f := from.perGrant(g.Key); f != nil {
			diff -= f.Amount
		}
		if diff <= 0 {
			continue
		}
		if err := s.startDiffAllowance(ctx, src, cardID, g, diff, anchor, end, now); err != nil {
			return err
		}
	}
	return nil
}

// startDiffAllowance 建一条差额计划：锚点、结束与卡相同，每个额度周期发 diff。卡已经开始时，已经过去的周期不补，当前周期
// 另发一笔补差桶 = diff × 当前周期的剩余占比（向上取整），到期与当前周期相同；之后的周期由定时任务发。
func (s *Service) startDiffAllowance(ctx context.Context, src Source, cardID string, g Grant, diff int64, anchor, end, now time.Time) error {
	per, err := ParsePeriod(g.Per)
	if err != nil {
		return fmt.Errorf("billing: invalid per on grant %s: %w", g.Key, err)
	}
	a := &Allowance{
		ID: newID(), UserID: src.UserID, Key: g.Key, Amount: diff, Per: g.Per, SourceType: src.Type, SourceID: src.ID,
		CardID: cardID, AnchorAt: anchor, NextAt: anchor, EndsAt: end,
	}
	if anchor.After(now) {
		return s.quota.CreateAllowance(ctx, a)
	}
	n := 0
	for !per.AddTo(anchor, n+1, s.cfg.Location).After(now) {
		n++
	}
	periodStart, periodEnd := per.AddTo(anchor, n, s.cfg.Location), per.AddTo(anchor, n+1, s.cfg.Location)
	a.Issued, a.NextAt = n+1, periodEnd
	if err := s.quota.CreateAllowance(ctx, a); err != nil {
		return err
	}
	granted := mulDivCeil(diff, periodEnd.Sub(now).Microseconds(), periodEnd.Sub(periodStart).Microseconds())
	if granted == 0 {
		return nil
	}
	expires := periodEnd
	if end.Before(expires) {
		expires = end
	}
	return s.addBucket(ctx, &Bucket{
		ID: newID(), UserID: src.UserID, Key: g.Key, Kind: BucketPeriod, SourceType: SourceAllowance, SourceID: a.ID,
		PeriodStart: &periodStart, Granted: granted, Remaining: granted, StartsAt: now, ExpiresAt: &expires,
	})
}
