package domain

import (
	"cmp"
	"context"
	"fmt"
	"maps"

	"slices"
	"strings"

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

// UpdateProduct 修改商品（后台），p.Version 是读到的版本。草稿可以改任何字段；发布后编码、类型、级别和时长不能改：
// 它们是订单、订阅的依据，要改就新建商品；也不能改回草稿（ProductStatus.canBecome）。
func (s *Service) UpdateProduct(ctx context.Context, p *Product) error {
	cur, err := s.catalog.GetProduct(ctx, p.ID)
	if err != nil {
		return err
	}
	p.normalize()
	if !cur.Status.canBecome(p.Status) {
		return ErrProductUnpublishable
	}
	if cur.Status != ProductDraft && cur.immutableChanged(p) {
		return ErrProductImmutable
	}
	if err := s.validateProduct(p, cur.Status == ProductDraft); err != nil {
		return err
	}
	return s.catalog.UpdateProduct(ctx, p)
}

// validateProduct 检查商品的字段，以及级别已登记。发布后级别不能改，不再检查（checkLevel 为 false）：业务减少级别后，
// 已发布的商品照样能改名称、状态（按最高登记级别对待）。
func (s *Service) validateProduct(p *Product, checkLevel bool) error {
	if err := p.validate(); err != nil {
		return err
	}
	if checkLevel {
		if err := s.requireLevel(p.Level); err != nil {
			return invalidProduct(err.Error())
		}
	}
	return nil
}

func (s *Service) GetProduct(ctx context.Context, id string) (*Product, error) {
	return s.catalog.GetProduct(ctx, id)
}

// ProductOptions 是表单里选商品用的商品（后台）：ids 非空时返回这些商品（不存在的不返回，非法 ID 返回
// ErrProductIDsInvalid，只按 f.Status 过滤，用来把已保存的 ID 显示成名称），否则按 f 筛选后取最新的 20 个：先筛再取，
// 符合条件但创建得早的商品不会因为不在全表最新的 20 个里而选不到。
func (s *Service) ProductOptions(ctx context.Context, f ProductFilter, ids []string) ([]*Product, error) {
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
		return slices.DeleteFunc(items, func(p *Product) bool { return len(f.Status) > 0 && !slices.Contains(f.Status, p.Status) }), nil
	}
	p, err := page.New(1, 20)
	if err != nil {
		return nil, err
	}
	r, err := s.catalog.ListProducts(ctx, f, page.Sort{Field: "created_at", Desc: true}, p)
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
	if _, ok := checkoutFor(ch, p.Kind); !ok {
		return ErrUnknownChannel
	}
	if l.PriceSource != PriceMerchant {
		return invalidListing("我方发起支付的渠道只能我方定价（merchant）")
	}
	for _, k := range refKeys(ch) {
		if strings.TrimSpace(l.ExternalRef[k.Key]) == "" {
			return invalidListing(fmt.Sprintf("渠道 %s 的上架项要填写 %s", l.Channel, cmp.Or(k.Title, k.Key)))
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

// CatalogItem 是商品列表里的一个商品：能看到的上架项、自动适用的优惠，和判断函数的结果。
type CatalogItem struct {
	Product  *Product
	Listings []*Listing
	// Ineligible 不为空时客户端展示但不能买（判断函数的结果，如 ErrSubscriptionActive、ErrPlanChangeUnsupported）。
	Ineligible error
	// Promotions 是自动适用的优惠（上架项 ID → 优惠后的单价），下单时不输入优惠码就按这个价格。
	Promotions map[string]PromotionPrice
	// Subscription 是这个商品对应的当前商店订阅，供客户端展示管理入口。
	Subscription *Subscription
}

// PromotionPrice 是优惠后的单价。
type PromotionPrice struct {
	PromotionID string
	Name        string
	AmountCents int64
}

// Catalog 返回这个客户端能看到的会员卡和订阅，按级别、编码排序：上架项 active、在上架时间窗内、平台/系统/版本匹配、
// 渠道已启用并且在客户端声明（或平台默认）的渠道里、我方发起支付的渠道在客户端的支付环境里有可用的场景，商品已发布。
// 推不出支付环境（网页、小程序没报系统）时返回 ErrClientOSRequired，不返回空列表。客户端自报的信息只决定展示，下单时
// 再校验一次（同一个 offer）。
func (s *Service) Catalog(ctx context.Context, userID string, client ClientContext) ([]CatalogItem, error) {
	env, err := PaymentEnvOf(client)
	if err != nil {
		return nil, err
	}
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
	now := s.now()
	held, err := s.holdings(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	out := []CatalogItem{}
	for _, p := range products {
		var item *CatalogItem
		for _, l := range byProduct[p.ID] {
			o, err := s.offer(ctx, userID, l, p, client, env, held, now)
			if err != nil {
				return nil, err
			}
			if o.Unavailable != nil {
				continue
			}
			if item == nil {
				item = &CatalogItem{Product: p, Ineligible: o.Ineligible, Subscription: currentSubscriptions[p.ID]}
			}
			item.Listings = append(item.Listings, l)
			if q := o.Promotion; q != nil {
				if item.Promotions == nil {
					item.Promotions = map[string]PromotionPrice{}
				}
				item.Promotions[l.ID] = PromotionPrice{PromotionID: q.Promotion.ID, Name: q.Promotion.Name, AmountCents: l.AmountCents - q.UnitOff}
			}
		}
		if item != nil {
			out = append(out, *item)
		}
	}
	slices.SortStableFunc(out, func(a, b CatalogItem) int {
		return cmp.Or(cmp.Compare(a.Product.Level, b.Product.Level), strings.Compare(string(a.Product.Kind), string(b.Product.Kind)),
			strings.Compare(a.Product.Code, b.Product.Code))
	})
	return out, nil
}

// Currency 是项目的币种（BILLING_CURRENCY）：上架项价格、优惠的减价金额、兑换码结算价都按它。
func (s *Service) Currency() string { return s.cfg.Currency }
