package domain

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"app.local/internal/kit/page"
)

// CreateProduct 新建商品（后台）。
func (s *Service) CreateProduct(ctx context.Context, p *Product) error {
	p.ID, p.Version = newID(), 1
	p.normalize()
	if err := s.validateProduct(p); err != nil {
		return err
	}
	return s.catalog.CreateProduct(ctx, p)
}

// UpdateProduct 修改商品（后台），p.Version 是读到的版本。草稿可以改任何字段；发布后编码、类型、计费周期和权益声明不能改：
// 它们是订单发放、发放计划和退款收回的依据，要改就新建商品；也不能改回草稿（ProductStatus.canBecome）。
func (s *Service) UpdateProduct(ctx context.Context, p *Product) error {
	cur, err := s.catalog.GetProduct(ctx, p.ID)
	if err != nil {
		return err
	}
	p.normalize()
	if !cur.Status.canBecome(p.Status) {
		return ErrProductUnpublishable
	}
	if cur.Status != ProductDraft && (p.Code != cur.Code || p.Kind != cur.Kind || p.Period != cur.Period || !reflect.DeepEqual(p.Grants, cur.Grants)) {
		return ErrProductImmutable
	}
	if err := s.validateProduct(p); err != nil {
		return err
	}
	return s.catalog.UpdateProduct(ctx, p)
}

// validateProduct 检查商品的声明，以及免费试用引用的资格规则都已登记。
func (s *Service) validateProduct(p *Product) error {
	if err := p.validate(); err != nil {
		return err
	}
	if p.Trial != nil {
		if err := s.requireRules(p.Trial.Rules); err != nil {
			return invalidProduct("免费试用的" + err.Error())
		}
	}
	return nil
}

func (s *Service) GetProduct(ctx context.Context, id string) (*Product, error) {
	return s.catalog.GetProduct(ctx, id)
}

func (s *Service) ListProducts(ctx context.Context, f ProductFilter, sort page.Sort, p page.Request) (page.Result[*Product], error) {
	return s.catalog.ListProducts(ctx, f, sort, p)
}

// ListingSummary 是一个商品的上架项概况（后台商品列表）：OnSale 是此刻能卖的个数——已上架、在上下架时间内、渠道已启用；
// 可见范围因端而异，不计入。
type ListingSummary struct {
	Total, OnSale int
}

// ListingSummaries 返回这些商品的上架项概况，没有上架项的商品不在结果里。
func (s *Service) ListingSummaries(ctx context.Context, productIDs []string) (map[string]ListingSummary, error) {
	ls, err := s.catalog.ListingsByProducts(ctx, productIDs)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := map[string]ListingSummary{}
	for _, l := range ls {
		v := out[l.ProductID]
		v.Total++
		if _, ok := s.channels.enabledChannel(l.Channel); ok && l.liveAt(now) {
			v.OnSale++
		}
		out[l.ProductID] = v
	}
	return out, nil
}

// ChannelOptions 是全部已实现渠道的能力（后台配置上架项用）。
func (s *Service) ChannelOptions() []ChannelOption {
	return s.channels.Options()
}

// CreateListing 新建上架项（后台）：渠道必须已实现并且能卖这类商品；我方发起支付的渠道只能我方定价。
func (s *Service) CreateListing(ctx context.Context, l *Listing) error {
	product, err := s.catalog.GetProduct(ctx, l.ProductID)
	if err != nil {
		return err
	}
	if err := s.prepareListing(l, product); err != nil {
		return err
	}
	l.ID, l.Version = newID(), 1
	return s.catalog.CreateListing(ctx, l)
}

// UpdateListing 修改上架项（后台），l.Version 是读到的版本；商品和渠道不能改。
func (s *Service) UpdateListing(ctx context.Context, l *Listing) error {
	cur, err := s.catalog.GetListing(ctx, l.ID)
	if err != nil {
		return err
	}
	l.ProductID, l.Channel = cur.ProductID, cur.Channel
	product, err := s.catalog.GetProduct(ctx, cur.ProductID)
	if err != nil {
		return err
	}
	if err := s.prepareListing(l, product); err != nil {
		return err
	}
	return s.catalog.UpdateListing(ctx, l)
}

// prepareListing 规范化上架项并校验：渠道已实现且能卖这类商品、定价方式、价格和可见范围。
func (s *Service) prepareListing(l *Listing, p *Product) error {
	l.normalize()
	ch, ok := s.channels.get(l.Channel)
	if !ok {
		return ErrUnknownChannel
	}
	if _, ok := ch.(Store); ok {
		if p.Kind != ProductSubscription {
			return ErrUnknownChannel
		}
		if l.PriceSource != PriceChannel {
			return invalidListing("商店订阅必须使用渠道定价（channel）")
		}
		if l.ExternalRef[StoreProductRefKey] == "" || l.ChannelApp == "" {
			return invalidListing("商店订阅必须填写渠道应用和 productId")
		}
		return l.validate()
	}
	checkout, ok := checkoutFor(ch, p.Kind)
	if !ok {
		return ErrUnknownChannel
	}
	if l.PriceSource != PriceMerchant {
		return invalidListing("我方发起支付的渠道只能我方定价（merchant）")
	}
	for _, pr := range l.Prices {
		if !slices.Contains(checkout.Currencies(), pr.Currency) {
			return invalidListing(fmt.Sprintf("渠道 %s 不收 %s，只收 %s", l.Channel, pr.Currency, strings.Join(checkout.Currencies(), "、")))
		}
	}
	return l.validate()
}

func (s *Service) GetListing(ctx context.Context, id string) (*Listing, error) {
	return s.catalog.GetListing(ctx, id)
}

func (s *Service) ListingsByProduct(ctx context.Context, productID string) ([]*Listing, error) {
	if _, err := s.catalog.GetProduct(ctx, productID); err != nil {
		return nil, err
	}
	return s.catalog.ListingsByProduct(ctx, productID)
}

// CreateMeter 新建计量项（后台）。
func (s *Service) CreateMeter(ctx context.Context, m *Meter) error {
	m.Version = 1
	m.normalize()
	if err := m.validate(); err != nil {
		return err
	}
	keys, err := s.catalog.GrantKeys(ctx)
	if err != nil {
		return err
	}
	if !slices.Contains(keys.QuotaKeys, m.QuotaKey) {
		return invalidMeter("额度 Key 要是某个商品权益里的额度（如 credits），请先在商品里声明这种额度")
	}
	if m.TierGroup != "" && !slices.Contains(keys.TierGroups, m.TierGroup) {
		return invalidMeter("档位组要是某个商品权益里的档位组（如 plan）")
	}
	return s.meters.CreateMeter(ctx, m)
}

// GrantKeys 是新建计量项时可选的额度 key 和档位组（后台）。
func (s *Service) GrantKeys(ctx context.Context) (GrantKeys, error) {
	return s.catalog.GrantKeys(ctx)
}

// UpdateMeter 修改计量项的名称和单位（后台）；编码、额度 key、档位组决定了已扣用量的含义，不能改。
func (s *Service) UpdateMeter(ctx context.Context, m *Meter) error {
	cur, err := s.meters.GetMeter(ctx, m.Code)
	if err != nil {
		return err
	}
	m.QuotaKey, m.TierGroup = cur.QuotaKey, cur.TierGroup
	m.normalize()
	if err := m.validate(); err != nil {
		return err
	}
	return s.meters.UpdateMeter(ctx, m)
}

func (s *Service) GetMeter(ctx context.Context, code string) (*Meter, error) {
	return s.meters.GetMeter(ctx, code)
}

func (s *Service) ListMeters(ctx context.Context) ([]*Meter, error) {
	return s.meters.ListMeters(ctx)
}

// CreateRate 新增一个费率版本（后台）。EffectiveFrom 为零值时从现在生效。
func (s *Service) CreateRate(ctx context.Context, r *Rate) error {
	m, err := s.meters.GetMeter(ctx, r.MeterCode)
	if err != nil {
		return err
	}
	if err := r.validate(); err != nil {
		return err
	}
	if r.TierLevel != nil && m.TierGroup == "" {
		return invalidMeter("计量项没有设置档位组，只能添加通用费率")
	}
	if r.EffectiveFrom.IsZero() {
		r.EffectiveFrom = s.now()
	}
	r.ID = newID()
	return s.meters.CreateRate(ctx, r)
}

func (s *Service) Rates(ctx context.Context, meterCode string) ([]*Rate, error) {
	if _, err := s.meters.GetMeter(ctx, meterCode); err != nil {
		return nil, err
	}
	return s.meters.Rates(ctx, meterCode)
}

// Catalog 是给某个客户端看的商品列表。
type Catalog struct {
	// Groups 是按档位组分组的订阅、月卡，组内按级别排序。
	Groups []CatalogGroup
	// Addons 是消耗型商品（加油包、充值等）、买断。
	Addons []CatalogItem
	Quota  []QuotaBalance
}

type CatalogGroup struct {
	Group        string
	CurrentLevel int
	// CurrentValidUntil 是当前档位最晚到什么时候会变。
	CurrentValidUntil *time.Time
	Tiers             []CatalogItem
}

type CatalogItem struct {
	Product  *Product
	Level    int
	Relation string
	// Eligible 为 false 时客户端展示但不能买（不满足 purchase_requires）。
	Eligible bool
	Listings []*Listing
	// Upgrades 是能补差价升级的上架项在各币种下的差价（上架项 ID → 币种 → 分）：用这个上架项和币种下单就是升级订单。
	Upgrades map[string]map[string]int64
	// Promotions 是自动适用的优惠（上架项 ID → 币种 → 优惠后的单价），下单时不输入优惠码就按这个价格。
	Promotions map[string]map[string]PromotionPrice
	// TrialAvailable 是用户现在能开通这个商品的免费试用（Service.StartTrial）。
	TrialAvailable bool
	// Subscription 是这个商品对应的当前商店订阅，供客户端展示管理入口。
	Subscription *Subscription
}

// PromotionPrice 是一个币种下优惠后的单价。
type PromotionPrice struct {
	PromotionID string
	Name        string
	AmountCents int64
}

// Catalog 返回这个客户端能看到的商品：上架项 active、在上架时间窗内、平台/系统/版本/地区匹配、渠道已启用并且在
// 客户端声明（或平台默认）的渠道里，商品已发布。客户端自报的信息只决定展示，下单时再校验一次。
func (s *Service) Catalog(ctx context.Context, userID string, client ClientContext) (*Catalog, error) {
	listings, err := s.catalog.ActiveListings(ctx)
	if err != nil {
		return nil, err
	}
	byProduct := map[string][]*Listing{}
	for _, l := range listings {
		byProduct[l.ProductID] = append(byProduct[l.ProductID], l)
	}
	products, err := s.catalog.ProductsByIDs(ctx, slices.Sorted(maps.Keys(byProduct)))
	if err != nil {
		return nil, err
	}
	currentSubscriptions := map[string]*Subscription{}
	if slices.ContainsFunc(products, func(p *Product) bool { return p.Kind == ProductSubscription }) {
		subscriptions, err := s.subscriptions.SubscriptionsByUser(ctx, userID)
		if err != nil {
			return nil, err
		}
		for _, sub := range subscriptions {
			if sub.DeletedAt != nil || sub.Status == SubscriptionExpired || sub.Status == SubscriptionRevoked {
				continue
			}
			current := currentSubscriptions[sub.ProductID]
			if current == nil || sub.ObservedAt.After(current.ObservedAt) {
				currentSubscriptions[sub.ProductID] = sub
			}
		}
	}
	held, err := s.holdings(ctx, userID)
	if err != nil {
		return nil, err
	}
	trialed, err := s.awards.TrialGroups(ctx, userID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := &Catalog{}
	groups := map[string]*CatalogGroup{}
	for _, p := range products {
		var item *CatalogItem
		for _, l := range byProduct[p.ID] {
			o, err := s.offer(ctx, userID, l, p, client, held, now)
			if err != nil {
				return nil, err
			}
			if o.Unavailable != nil {
				continue
			}
			if item == nil {
				item = &CatalogItem{Product: p, Level: o.Level, Relation: o.Relation, Eligible: o.Ineligible == nil, Subscription: currentSubscriptions[p.ID]}
			}
			item.Listings = append(item.Listings, l)
			for cur, q := range o.Upgrade {
				if item.Upgrades == nil {
					item.Upgrades = map[string]map[string]int64{}
				}
				if item.Upgrades[l.ID] == nil {
					item.Upgrades[l.ID] = map[string]int64{}
				}
				item.Upgrades[l.ID][cur] = q.AmountCents
			}
			for cur, q := range o.Promotion {
				price, _ := l.Price(cur)
				if item.Promotions == nil {
					item.Promotions = map[string]map[string]PromotionPrice{}
				}
				if item.Promotions[l.ID] == nil {
					item.Promotions[l.ID] = map[string]PromotionPrice{}
				}
				item.Promotions[l.ID][cur] = PromotionPrice{PromotionID: q.Promotion.ID, Name: q.Promotion.Name, AmountCents: price.AmountCents - q.UnitOff}
			}
		}
		if item == nil {
			continue
		}
		group, _, ok := p.Tier()
		if p.Trial != nil && !slices.Contains(trialed, group) {
			if item.TrialAvailable, err = s.trialEligible(ctx, userID, p, client, held); err != nil {
				return nil, err
			}
		}
		if !ok {
			out.Addons = append(out.Addons, *item)
			continue
		}
		cur := held.tiers[group]
		g, ok := groups[group]
		if !ok {
			g = &CatalogGroup{Group: group, CurrentLevel: cur.Level, CurrentValidUntil: cur.ValidUntil}
			groups[group] = g
		}
		g.Tiers = append(g.Tiers, *item)
	}
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		g := groups[name]
		slices.SortStableFunc(g.Tiers, func(a, b CatalogItem) int { return a.Level - b.Level })
		out.Groups = append(out.Groups, *g)
	}
	slices.SortStableFunc(out.Addons, func(a, b CatalogItem) int { return strings.Compare(a.Product.Code, b.Product.Code) })
	if out.Quota, err = s.Balances(ctx, userID); err != nil {
		return nil, err
	}
	return out, nil
}
