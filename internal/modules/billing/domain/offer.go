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

// Offer 是一个上架项此刻对某个用户、某个客户端的报价。商品列表和下单都由 Service.offer 算出，判断只有这一处；
// 以后的升级补差价也加在这里。
type Offer struct {
	Listing *Listing
	Product *Product
	// Checkout 是可以下单时的支付能力。
	Checkout Checkout
	// Unavailable 不为空时这个上架项对这个客户端不可买（ErrListingUnavailable、ErrChannelUnavailable），不出现在商品列表里。
	Unavailable error
	// Ineligible 不为空时用户没有购买资格（ErrPlanChangeUnsupported、ErrNotEligible、ErrAlreadyOwned）：商品列表照常
	// 展示，标成不能买。
	Ineligible error
	// Level、Relation 只对订阅和月卡有值：商品的档位级别，和它相对用户当前档位的关系。
	Level    int
	Relation string
}

// holdings 是用户当前持有的权益，一次读出，计算多个上架项的报价时共用。
type holdings struct {
	tiers map[string]Entitlement
}

func (s *Service) holdings(ctx context.Context, userID string) (*holdings, error) {
	es, err := s.Entitlements(ctx, userID)
	if err != nil {
		return nil, err
	}
	h := &holdings{tiers: map[string]Entitlement{}}
	for _, e := range es {
		if e.Type == EntitlementTier {
			h.tiers[e.Name] = e
		}
	}
	return h, nil
}

// offer 算出上架项的报价。可买的条件：商品已发布、上架项对客户端可见、渠道在客户端可用的渠道里并且已启用、渠道能卖
// 这类商品、iOS 端不用我方发起的支付。资格：不是比当前有效档位低的档位商品（降级），满足 purchase_requires 要求的档位，
// 买断商品没有已付的订单。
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
	if ok {
		o.Checkout, ok = checkoutFor(ch, p.Kind)
	}
	if !ok {
		o.Unavailable = ErrChannelUnavailable
		return o, nil
	}
	if slices.Contains(checkoutBlockedPlatforms, client.Platform) {
		o.Unavailable = ErrListingUnavailable
		return o, nil
	}
	// 不能降级：当前有效档位更高时，低档位那段会被盖住，等于白买，当前档位到期后再买。现在只有月卡能卖，所以对所有带档位
	// 的商品生效；接入能卖自动续费订阅的渠道时，订阅的降级改为下个计费周期生效，这里要按商品类型区分。
	if o.Relation == RelationDowngrade {
		o.Ineligible = ErrPlanChangeUnsupported
		return o, nil
	}
	if r := p.PurchaseRequires; r != nil && h.tiers[r.Group].Level < r.MinTierLevel {
		o.Ineligible = ErrNotEligible
		return o, nil
	}
	if p.Kind == ProductNonConsumable {
		owned, err := s.orders.HasPaid(ctx, userID, p.ID)
		if err != nil {
			return o, err
		}
		if owned {
			o.Ineligible = ErrAlreadyOwned
		}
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
