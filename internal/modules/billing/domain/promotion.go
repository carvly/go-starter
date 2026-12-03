package domain

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"app.local/internal/kit/errs"
)

// DiscountType 是我方算价的优惠怎么减。
type DiscountType string

const (
	DiscountPercent    DiscountType = "percent"     // 按百分比减
	DiscountAmount     DiscountType = "amount"      // 每件减固定金额
	DiscountFixedPrice DiscountType = "fixed_price" // 每件按固定价格卖
)

// Discount 是优惠的减价方式。金额按币种写：上架项的某个币种没有写时，这个币种不享受优惠。
type Discount struct {
	Type DiscountType `json:"type"`
	// Percent 是减去的百分比，1 到 99（20 表示八折）；只用于 percent。
	Percent int64 `json:"percent,omitempty"`
	// Amounts 是币种 → 每件减多少（amount）或每件卖多少（fixed_price），最小货币单位。
	Amounts map[string]int64 `json:"amounts,omitempty"`
}

// unitOff 是单价 price 在这个优惠下每件减多少；不享受优惠时返回 0。优惠后每件至少付 1 个最小货币单位：免费发放走兑换码
// 或授予，不走订单。
func (d Discount) unitOff(p Price) int64 {
	var off int64
	switch d.Type {
	case DiscountPercent:
		off = mulDivFloor(p.AmountCents, d.Percent, 100)
	case DiscountAmount:
		off = d.Amounts[p.Currency]
	case DiscountFixedPrice:
		if fixed, ok := d.Amounts[p.Currency]; ok {
			off = p.AmountCents - fixed
		}
	}
	return max(min(off, p.AmountCents-1), 0)
}

// Bonus 是支付成功时另发的一笔一次性额度（桶的种类是 bonus），不改商品的权益；全额退款时作废剩余。
type Bonus struct {
	Key    string `json:"key"`
	Amount int64  `json:"amount"`
	// ValidFor 为空表示永久。
	ValidFor string `json:"valid_for,omitempty"`
}

// PromotionConditions 是优惠的资格：billing 自己能判断的条件写成声明，其余（新用户、老用户召回等）是业务策略，由 Rules
// 列出的业务规则判断（Service.AddEligibilityRule）。都满足才能用，空的条件不限。
type PromotionConditions struct {
	// MinTier 要求用户在某个档位组的当前级别不低于它（如"Max 用户买加油包 8 折"）。
	MinTier   *Requirement `json:"min_tier,omitempty"`
	Platforms []string     `json:"platforms,omitempty"`
	Regions   []string     `json:"regions,omitempty"`
	UserIDs   []string     `json:"user_ids,omitempty"`
	Rules     []string     `json:"rules,omitempty"`
}

// PromotionStatus 是优惠的状态：停用后不再适用，已下单的订单不受影响。
type PromotionStatus string

const (
	PromotionActive   PromotionStatus = "active"
	PromotionDisabled PromotionStatus = "disabled"
)

// Promotion 是我方算价的优惠，只用于我方定价的渠道：下单金额 = 原价 − 每件优惠 × 件数。一单最多一个优惠，升级补差价的
// 订单不用优惠。Code 为空时满足资格自动适用（多个时取减得最多的），否则下单时要输入优惠码。
type Promotion struct {
	ID   string
	Name string
	// Code 是优惠码（大写），为空表示自动适用。
	Code       string
	ProductIDs []string
	Discount   Discount
	Bonus      *Bonus
	Conditions PromotionConditions
	// TotalLimit 是总共能用几次，0 表示不限；Used 是已经占用的次数（下单时预占，关单释放）。
	TotalLimit  int64
	Used        int64
	OncePerUser bool
	StartsAt    *time.Time
	EndsAt      *time.Time
	Status      PromotionStatus
	Version     int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// open 报告 now 时优惠是否启用并在有效期内（不含名额、每人一次和资格）。
func (p *Promotion) open(now time.Time) bool {
	return p.Status == PromotionActive && (p.StartsAt == nil || !now.Before(*p.StartsAt)) && (p.EndsAt == nil || now.Before(*p.EndsAt))
}

// exhausted 报告名额是否已经用完。只用于展示和提前报错，下单时的预占另用条件更新判断。
func (p *Promotion) exhausted() bool { return p.TotalLimit > 0 && p.Used >= p.TotalLimit }

// matches 报告优惠的声明式条件是否满足（业务规则另外判断）。
func (p *Promotion) matches(userID, productID string, client ClientContext, h *holdings) bool {
	c := p.Conditions
	switch {
	case !slices.Contains(p.ProductIDs, productID):
		return false
	case c.MinTier != nil && h.tiers[c.MinTier.Group].Level < c.MinTier.MinTierLevel:
		return false
	case len(c.Platforms) > 0 && !slices.Contains(c.Platforms, client.Platform):
		return false
	case len(c.Regions) > 0 && !slices.Contains(c.Regions, client.Region):
		return false
	case len(c.UserIDs) > 0 && !slices.Contains(c.UserIDs, userID):
		return false
	}
	return true
}

// RedemptionStatus 是一次优惠占用的状态：下单时预占，支付成功核销，关单释放（释放后名额和每人一次都还回去）。
type RedemptionStatus string

const (
	RedemptionReserved RedemptionStatus = "reserved"
	RedemptionConsumed RedemptionStatus = "consumed"
	RedemptionReleased RedemptionStatus = "released"
)

// Redemption 是一笔订单对优惠的占用，一单最多一条。
type Redemption struct {
	OrderID     string
	PromotionID string
	UserID      string
	// OncePerUser 冗余自优惠：每人一次由 (promotion_id, user_id) 上的部分唯一索引保证。
	OncePerUser bool
	// Bonus 是下单时优惠的赠送额度快照：入账时按它发放，下单后修改优惠不影响这笔订单。
	Bonus     *Bonus
	Status    RedemptionStatus
	CreatedAt time.Time
}

var promotionCodePattern = regexp.MustCompile(`^[A-Z0-9_-]{3,32}$`)

// normalizePromotionCode 是优惠码的规范写法：去空白、转大写。
func normalizePromotionCode(code string) string { return strings.ToUpper(strings.TrimSpace(code)) }

func invalidPromotion(msg string) error {
	return errs.New(errs.KindInvalid, "billing_promotion_invalid", msg)
}

func (p *Promotion) normalize() {
	p.Name = strings.TrimSpace(p.Name)
	p.Code = normalizePromotionCode(p.Code)
	p.Conditions.Regions = normalizeRegions(p.Conditions.Regions)
	slices.Sort(p.ProductIDs)
	p.ProductIDs = slices.Compact(p.ProductIDs)
	if len(p.Discount.Amounts) > 0 {
		amounts := map[string]int64{}
		for cur, v := range p.Discount.Amounts {
			amounts[strings.ToUpper(strings.TrimSpace(cur))] = v
		}
		p.Discount.Amounts = amounts
	}
}

// validate 检查优惠的声明；商品是否存在、资格规则是否登记由 Service 检查。
func (p *Promotion) validate() error {
	switch {
	case p.Name == "" || len([]rune(p.Name)) > 100:
		return invalidPromotion("名称不能为空，不超过 100 个字")
	case p.Code != "" && !promotionCodePattern.MatchString(p.Code):
		return invalidPromotion("优惠码是 3 到 32 位的字母、数字、下划线、连字符；不填表示满足资格自动适用")
	case len(p.ProductIDs) == 0:
		return invalidPromotion("至少要适用一个商品")
	case p.Status != PromotionActive && p.Status != PromotionDisabled:
		return invalidPromotion("状态只能是 active 或 disabled")
	case p.TotalLimit < 0:
		return invalidPromotion("总次数不能小于 0（0 表示不限）")
	case p.StartsAt != nil && p.EndsAt != nil && !p.EndsAt.After(*p.StartsAt):
		return invalidPromotion("结束时间要晚于开始时间")
	}
	d := p.Discount
	switch d.Type {
	case DiscountPercent:
		if d.Percent < 1 || d.Percent > 99 || len(d.Amounts) > 0 {
			return invalidPromotion("按百分比减只写 percent，1 到 99")
		}
	case DiscountAmount, DiscountFixedPrice:
		if d.Percent != 0 || len(d.Amounts) == 0 {
			return invalidPromotion("减固定金额、固定价格要按币种写 amounts，不写 percent")
		}
		for cur, v := range d.Amounts {
			if !currencyPattern.MatchString(cur) || v <= 0 {
				return invalidPromotion("amounts 要写三位大写币种代码和大于 0 的金额（最小货币单位）")
			}
		}
	default:
		return invalidPromotion("减价方式只能是 percent、amount、fixed_price")
	}
	if b := p.Bonus; b != nil {
		if !codePattern.MatchString(b.Key) || b.Amount <= 0 {
			return invalidPromotion("赠送额度要写 key（小写编码）和大于 0 的数量")
		}
		if b.ValidFor != "" {
			if _, err := ParsePeriod(b.ValidFor); err != nil {
				return invalidPromotion("赠送额度的 valid_for 要写成 P30D 这样的有效期，不填表示永久")
			}
		}
	}
	if r := p.Conditions.MinTier; r != nil && (!codePattern.MatchString(r.Group) || r.MinTierLevel < 1) {
		return invalidPromotion("档位条件要写档位组和不小于 1 的最低档位")
	}
	if err := validateRules(p.Conditions.Rules); err != nil {
		return invalidPromotion(err.Error())
	}
	return nil
}
