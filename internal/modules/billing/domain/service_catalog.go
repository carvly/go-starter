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
	if err := s.validateProduct(p, true); err != nil {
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
	if err := s.validateProduct(p, cur.Status == ProductDraft); err != nil {
		return err
	}
	return s.catalog.UpdateProduct(ctx, p)
}

// validateProduct 检查商品的声明，以及引用的名字都已登记。发布后权益不能改，不再检查（checkGrants 为 false）：
// 开发后来停用了某个名字时，已发布的商品照样能改名称、状态。
func (s *Service) validateProduct(p *Product, checkGrants bool) error {
	if err := p.validate(); err != nil {
		return err
	}
	if checkGrants {
		if err := s.requireGrants(p.Grants); err != nil {
			return invalidProduct(err.Error())
		}
	}
	if err := s.requireConditions(p.PurchaseRequires); err != nil {
		return invalidProduct("购买资格：" + err.Error())
	}
	if p.Trial != nil {
		if err := s.requireConditions(p.Trial.Conditions); err != nil {
			return invalidProduct("免费试用：" + err.Error())
		}
	}
	return nil
}

func (s *Service) GetProduct(ctx context.Context, id string) (*Product, error) {
	return s.catalog.GetProduct(ctx, id)
}

// ProductOptions 是表单里选商品用的商品（后台）：ids 非空时返回这些商品（不存在的不返回，非法 ID 返回
// ErrProductIDsInvalid），否则按 keyword 搜索最新的 20 个。statuses 为空不限状态。
func (s *Service) ProductOptions(ctx context.Context, keyword string, ids []string, statuses []ProductStatus) ([]*Product, error) {
	if len(ids) > 0 {
		if len(ids) > 100 {
			return nil, ErrProductIDsInvalid
		}
		for i, id := range ids {
			v, ok := normalizeUUID(id)
			if !ok {
				return nil, ErrProductIDsInvalid
			}
			ids[i] = v
		}
		items, err := s.catalog.ProductsByIDs(ctx, ids)
		if err != nil {
			return nil, err
		}
		return slices.DeleteFunc(items, func(p *Product) bool { return len(statuses) > 0 && !slices.Contains(statuses, p.Status) }), nil
	}
	p, err := page.New(1, 20)
	if err != nil {
		return nil, err
	}
	r, err := s.catalog.ListProducts(ctx, ProductFilter{Keyword: keyword, Status: statuses}, page.Sort{Field: "created_at", Desc: true}, p)
	if err != nil {
		return nil, err
	}
	return r.Items, nil
}

// normalizeProductFilter 规范化列表筛选里的商品 ID，空表示不筛选。
func normalizeProductFilter(id *string) error {
	if *id == "" {
		return nil
	}
	v, ok := normalizeUUID(*id)
	if !ok {
		return ErrProductIDsInvalid
	}
	*id = v
	return nil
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
	if err := s.requireConditions(l.Audience); err != nil {
		return invalidListing("可见范围：" + err.Error())
	}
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

// MeterSummary 是后台计量项列表的一行：登记的计量项和现在生效的价格。
type MeterSummary struct {
	MeterDefinition
	CurrentRates []*Rate
}

// ListMeters 是登记过的全部计量项和各自现在生效的价格（后台）。
func (s *Service) ListMeters(ctx context.Context) ([]MeterSummary, error) {
	now := s.now()
	out := make([]MeterSummary, 0, len(s.defs.list.Meters))
	for _, m := range s.defs.list.Meters {
		rates, err := s.meters.Rates(ctx, m.Name)
		if err != nil {
			return nil, err
		}
		out = append(out, MeterSummary{MeterDefinition: m, CurrentRates: currentRates(rates, now)})
	}
	return out, nil
}

// CreateRate 新增一个费率版本（后台）。EffectiveFrom 为零值时从现在生效。计量项没登记（开发后来去掉了）返回
// ErrMeterNotFound：已有的费率保留，但不能再调价。
func (s *Service) CreateRate(ctx context.Context, r *Rate) error {
	m, err := s.requireMeter(r.MeterCode)
	if err != nil {
		return ErrMeterNotFound
	}
	if err := r.validate(); err != nil {
		return err
	}
	if r.TierLevel != nil {
		if m.TierGroup == "" {
			return invalidMeter("计量项没有设置档位组，只能添加通用费率")
		}
		if err := s.requireTier(m.TierGroup, *r.TierLevel); err != nil {
			return invalidMeter(err.Error())
		}
	}
	if r.EffectiveFrom.IsZero() {
		r.EffectiveFrom = s.now()
	}
	r.ID = newID()
	return s.meters.CreateRate(ctx, r)
}

func (s *Service) Rates(ctx context.Context, meterCode string) ([]*Rate, error) {
	if _, err := s.requireMeter(meterCode); err != nil {
		return nil, ErrMeterNotFound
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
