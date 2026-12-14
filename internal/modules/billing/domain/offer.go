package domain

import (
	"context"
	"slices"
	"time"
)

// Offer 是一个上架项此刻对某个用户、某个客户端的报价：能不能买和自动适用的优惠。商品列表和下单都由 Service.offer 算出，
// 判断只有这一处。
type Offer struct {
	Listing *Listing
	Product *Product
	// Checkout 是我方发起支付的能力；Store 是商店托管购买的能力，一个上架项恰好使用其中一种。
	Checkout Checkout
	Store    Store
	// Unavailable 不为空时这个上架项对这个客户端不可买（ErrListingUnavailable、ErrChannelUnavailable、
	// ErrPaymentSceneUnavailable），不出现在商品列表里。
	Unavailable error
	// Ineligible 不为空时用户现在不能买（判断函数的结果：ErrSubscriptionActive、ErrPlanChangeUnsupported 等）：商品列表
	// 照常展示，标成不能买。
	Ineligible error
	// Promotion 是自动适用的优惠，下单时没有输入优惠码就用它；没有时为 nil。
	Promotion *PromotionQuote
	// Scene、App 是我方发起支付的渠道在客户端支付环境里的支付场景和渠道应用（Checkout.ResolveScene），下单时记在订单上。
	Scene string
	App   string
}

// offer 算出上架项的报价。可买的条件：商品已发布、上架项对客户端可见、渠道在客户端可用的渠道里并且已启用、渠道能卖
// 这类商品；我方发起支付的渠道还要求支付环境允许（iOS App 不行）并且渠道在这个环境里有可用的支付场景。能不能买由判断
// 函数决定（会员卡按 allowCard，订阅按 allowSubscription）。env 是 PaymentEnvOf(client) 的结果。
func (s *Service) offer(ctx context.Context, userID string, l *Listing, p *Product, client ClientContext, env PaymentEnv, h *holdings, now time.Time) (Offer, error) {
	o := Offer{Listing: l, Product: p}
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
	if o.Checkout != nil {
		if !env.checkoutAllowed() {
			o.Unavailable = ErrListingUnavailable
			return o, nil
		}
		scene, app, err := o.Checkout.ResolveScene(env)
		if err != nil {
			o.Unavailable = err
			return o, nil
		}
		o.Scene, o.App = scene, app
	}
	if p.Kind == ProductSubscription {
		o.Ineligible = h.allowSubscription(p.Level)
	} else {
		o.Ineligible = h.allowCard(p.Level)
	}
	if o.Ineligible != nil || o.Store != nil {
		return o, nil
	}
	promo, err := s.autoPromotionQuote(ctx, userID, l, p, client, h, now)
	if err != nil {
		return o, err
	}
	o.Promotion = promo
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
