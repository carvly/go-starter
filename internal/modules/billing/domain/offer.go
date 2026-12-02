package domain

import (
	"context"
	"slices"
	"time"
)

// 商品在档位组里相对用户当前档位的关系。
const (
	RelationNew       = "new"
	RelationUpgrade   = "upgrade"
	RelationCurrent   = "current"
	RelationDowngrade = "downgrade"
)

// Offer 是一个上架项此刻对某个用户、某个客户端的报价：能不能买、相对当前档位的关系、升级补差价和自动适用的优惠。
// 商品列表和下单都由 Service.offer 算出，判断只有这一处。
type Offer struct {
	Listing *Listing
	Product *Product
	// Checkout 是我方发起支付的能力；Store 是商店托管购买的能力，一个上架项恰好使用其中一种。
	Checkout Checkout
	Store    Store
	// Unavailable 不为空时这个上架项对这个客户端不可买（ErrListingUnavailable、ErrChannelUnavailable），不出现在商品列表里。
	Unavailable error
	// Ineligible 不为空时用户没有购买资格（ErrPlanChangeUnsupported、ErrNotEligible、ErrAlreadyOwned）：商品列表照常
	// 展示，标成不能买。
	Ineligible error
	// Level、Relation 只对订阅和月卡有值：商品的档位级别，和它相对用户当前档位的关系。
	Level    int
	Relation string
	// Upgrade 只在 relation=upgrade 并且能补差价时有值：按币种给出补差价的报价，下单时用这个币种就是升级订单（金额是差价），
	// 没有报价的币种按普通购买（新卡与当前档位并行）。
	Upgrade map[string]*UpgradeQuote
	// Promotion 是按币种自动适用的优惠（不含有升级报价的币种），下单时没有输入优惠码就用它。
	Promotion map[string]*PromotionQuote
}

// holdings 是用户当前持有的权益，一次读出，计算多个上架项的报价时共用。
type holdings struct {
	tiers map[string]Entitlement
	// owned 是有仍然有效的时段来自它的商品：买断商品是否已拥有按它判断（退款截断后自然不再拥有）。
	owned map[string]bool
	// units 是每个档位组里当前有效级别的全部时段（含还没开始的续卡），也就是升级要升的那些卡，按档位组懒加载。
	units map[string][]upgradeUnit
	// autos、used 是自动适用的优惠和用户占用着的优惠，懒加载。
	autos []*Promotion
	used  map[string]bool
}

func (s *Service) holdings(ctx context.Context, userID string) (*holdings, error) {
	es, err := s.Entitlements(ctx, userID)
	if err != nil {
		return nil, err
	}
	h := &holdings{tiers: map[string]Entitlement{}, owned: map[string]bool{}, units: map[string][]upgradeUnit{}}
	for _, e := range es {
		if e.Type == EntitlementTier {
			h.tiers[e.Name] = e
		}
	}
	owned, err := s.entitlements.OwnedProducts(ctx, userID, s.now())
	if err != nil {
		return nil, err
	}
	for _, id := range owned {
		h.owned[id] = true
	}
	return h, nil
}

// offer 算出上架项的报价。可买的条件：商品已发布、上架项对客户端可见、渠道在客户端可用的渠道里并且已启用、渠道能卖
// 这类商品、iOS 端不用我方发起的支付。资格：不是比当前有效档位低的档位商品（降级），满足 purchase_requires 要求的档位，
// 买断商品还没有拥有。比当前档位高的月卡在能补差价时给出升级报价（upgradeQuotes）；其余币种给出自动适用的优惠。
func (s *Service) offer(ctx context.Context, userID string, l *Listing, p *Product, client ClientContext, h *holdings, now time.Time) (Offer, error) {
	o := Offer{Listing: l, Product: p}
	if group, level, ok := p.Tier(); ok {
		o.Level = level
		switch cur := h.tiers[group].Level; {
		case cur == 0:
			o.Relation = RelationNew
		case level > cur:
			o.Relation = RelationUpgrade
		case level == cur:
			o.Relation = RelationCurrent
		default:
			o.Relation = RelationDowngrade
		}
	}
	if p.Status != ProductActive || !l.visibleTo(client, now) || !slices.Contains(s.channelsFor(client), l.Channel) {
		o.Unavailable = ErrListingUnavailable
		return o, nil
	}
	ch, ok := s.channels.enabledChannel(l.Channel)
	if ok && p.Kind == ProductSubscription {
		o.Store, ok = ch.(Store)
	} else if ok {
		o.Checkout, ok = checkoutFor(ch, p.Kind)
	}
	if !ok {
		o.Unavailable = ErrChannelUnavailable
		return o, nil
	}
	if o.Checkout != nil && slices.Contains(checkoutBlockedPlatforms, client.Platform) {
		o.Unavailable = ErrListingUnavailable
		return o, nil
	}
	// 月卡不能降级：当前有效档位更高时，低档位那段会被盖住，等于白买；商店订阅的延期降级由渠道处理。
	if o.Relation == RelationDowngrade && p.Kind != ProductSubscription {
		o.Ineligible = ErrPlanChangeUnsupported
		return o, nil
	}
	if r := p.PurchaseRequires; r != nil && h.tiers[r.Group].Level < r.MinTierLevel {
		o.Ineligible = ErrNotEligible
		return o, nil
	}
	if p.Kind == ProductNonConsumable && h.owned[p.ID] {
		o.Ineligible = ErrAlreadyOwned
		return o, nil
	}
	if o.Relation == RelationUpgrade && o.Checkout != nil {
		quotes, err := s.upgradeQuotes(ctx, userID, l, p, o.Checkout, h, now)
		if err != nil {
			return o, err
		}
		o.Upgrade = quotes
	}
	if o.Store == nil {
		promos, err := s.autoPromotionQuotes(ctx, userID, l, p, client, h, o.Upgrade, now)
		if err != nil {
			return o, err
		}
		o.Promotion = promos
	}
	return o, nil
}

// channelsFor 是这个客户端可以用的渠道：客户端声明的、平台默认的，或者全部已启用的。
func (s *Service) channelsFor(c ClientContext) []string {
	if len(c.Channels) > 0 {
		return c.Channels
	}
	if d, ok := s.cfg.DefaultChannels[c.Platform]; ok {
		return d
	}
	return s.channels.enabled
}
