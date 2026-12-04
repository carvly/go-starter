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
	DiscountPercent DiscountType = "percent" // 按百分比减
	DiscountAmount  DiscountType = "amount"  // 每件减固定金额
)

// Discount 是优惠的减价方式。金额按币种写：上架项的某个币种没有写时，这个币种不享受优惠。
type Discount struct {
	Type DiscountType `json:"type"`
	// Percent 是减去的百分比，1 到 99（20 表示八折）；只用于 percent。
	Percent int64 `json:"percent,omitempty"`
	// Amounts 是币种 → 每件减多少，最小货币单位；只用于 amount。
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
	}
	return max(min(off, p.AmountCents-1), 0)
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
	// Conditions 是谁能用（端、系统、版本、会员级别、业务规则），空的不限。
	Conditions Conditions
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
	Status      RedemptionStatus
	CreatedAt   time.Time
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
	p.Conditions.normalize()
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
	case DiscountAmount:
		if d.Percent != 0 || len(d.Amounts) == 0 {
			return invalidPromotion("每件减金额要按币种写 amounts，不写 percent")
		}
		for cur, v := range d.Amounts {
			if !currencyPattern.MatchString(cur) || v <= 0 {
				return invalidPromotion("amounts 要写三位大写币种代码和大于 0 的金额（最小货币单位）")
			}
		}
	default:
		return invalidPromotion("减价方式只能是 percent、amount")
	}
	if err := p.Conditions.validate(promotionFields); err != nil {
		return invalidPromotion(err.Error())
	}
	return nil
}
