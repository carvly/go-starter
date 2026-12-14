package domain

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"app.local/internal/kit/errs"
)

// ProductKind 是商品类型：billing 只卖会员。
type ProductKind string

const (
	// ProductMembershipCard 是会员卡：级别 + 时长，一次性付费，可以一次买多件（微信支付、支付宝、小程序虚拟支付）。
	ProductMembershipCard ProductKind = "membership_card"
	// ProductSubscription 是自动续费订阅：级别；周期由商店决定，商品不存周期。
	ProductSubscription ProductKind = "subscription"
)

func (v ProductKind) Valid() bool { return v == ProductMembershipCard || v == ProductSubscription }

// ProductStatus 是商品状态：草稿不出现在商品列表里；归档停止售卖。
type ProductStatus string

const (
	ProductDraft    ProductStatus = "draft"
	ProductActive   ProductStatus = "active"
	ProductArchived ProductStatus = "archived"
)

func (v ProductStatus) Valid() bool {
	switch v {
	case ProductDraft, ProductActive, ProductArchived:
		return true
	}
	return false
}

// canBecome 是状态转换规则：草稿可以发布或直接归档；已发布和已归档之间可以互转；任何状态都不能回到草稿（草稿能改类型、
// 级别和时长）。
func (v ProductStatus) canBecome(next ProductStatus) bool {
	return v == next || v == ProductDraft || next != ProductDraft
}

// Product 是渠道无关的商品，只用于售卖：会员卡是“级别 + 时长”，订阅是“级别”。价格不在商品上，在上架项上。
type Product struct {
	ID          string
	Code        string // 稳定的业务编码，唯一，发布后不能改
	Kind        ProductKind
	Title       string
	Description string
	// Level 是会员级别。
	Level int
	// Duration 是会员卡每件的时长（P1M、P3M、P1Y）；订阅为空。
	Duration  string
	Status    ProductStatus
	Version   int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

var codePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func invalidProduct(msg string) error {
	return errs.New(errs.KindInvalid, "billing_product_invalid", msg)
}

func (p *Product) normalize() {
	p.Code = strings.TrimSpace(p.Code)
	p.Title = strings.TrimSpace(p.Title)
	p.Description = strings.TrimSpace(p.Description)
	p.Duration = strings.TrimSpace(p.Duration)
}

// validate 检查商品自己的字段；级别有没有登记由 Service 检查。文案直接显示在后台，说明哪一项、怎么改。
func (p *Product) validate() error {
	switch {
	case !codePattern.MatchString(p.Code):
		return invalidProduct("编码只能是小写字母开头的小写字母、数字、下划线，不超过 64 个字符")
	case p.Title == "" || len([]rune(p.Title)) > 100:
		return invalidProduct("名称不能为空，不超过 100 个字")
	case len([]rune(p.Description)) > 1000:
		return invalidProduct("说明不超过 1000 个字")
	case !p.Kind.Valid():
		return invalidProduct("商品类型只能是会员卡或订阅")
	case !p.Status.Valid():
		return invalidProduct("商品状态不合法")
	case p.Kind == ProductSubscription && p.Duration != "":
		return invalidProduct("订阅的周期由商店决定，不写时长")
	}
	if p.Kind == ProductMembershipCard {
		if _, err := parseDuration(p.Duration); err != nil {
			return invalidProduct("会员卡的" + err.Error())
		}
	}
	return nil
}

// immutableChanged 报告已发布的商品改了不能改的字段：编码、类型、级别、时长是订单、订阅的依据。
func (p *Product) immutableChanged(next *Product) bool {
	return p.Code != next.Code || p.Kind != next.Kind || p.Level != next.Level || p.Duration != next.Duration
}

// validateRules 检查资格规则的名字；规则有没有登记由 Service 检查（requireRules）。
func validateRules(rules []string) error {
	seen := map[string]bool{}
	for _, r := range rules {
		if !codePattern.MatchString(r) || seen[r] {
			return errors.New("资格规则要写登记过的规则名（小写编码），不能重复")
		}
		seen[r] = true
	}
	return nil
}

// PriceSource 是价格由谁决定。
type PriceSource string

const (
	PriceMerchant PriceSource = "merchant" // 我方定价：下单金额取上架项价格
	PriceChannel  PriceSource = "channel"  // 渠道定价：上架项价格只是参考价，以渠道成交价为准
)

// ListingStatus 是上架项状态。
type ListingStatus string

const (
	ListingDraft    ListingStatus = "draft"
	ListingActive   ListingStatus = "active"
	ListingArchived ListingStatus = "archived"
)

func (v ListingStatus) Valid() bool {
	switch v {
	case ListingDraft, ListingActive, ListingArchived:
		return true
	}
	return false
}

// Listing 是"商品在某个渠道、对某些端"的上架项。
type Listing struct {
	ID         string
	ProductID  string
	Channel    string
	ChannelApp string
	// ExternalRef 是渠道里的商品标识（Apple productId 等）；我方定价的渠道为空。
	ExternalRef map[string]string
	PriceSource PriceSource
	// Audience 是对哪些客户端可见（只允许端、系统、版本）。
	Audience Conditions
	StartsAt *time.Time
	EndsAt   *time.Time
	Sort     int
	Status   ListingStatus
	// AmountCents 是项目币种（Config.Currency）的单价，最小货币单位：我方定价时就是下单单价，必填；渠道定价时是参考价，
	// 0 表示没有。
	AmountCents int64
	Version     int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func invalidListing(msg string) error {
	return errs.New(errs.KindInvalid, "billing_listing_invalid", msg)
}

// validate 检查上架项本身；渠道是否存在、能不能卖这类商品由 Service 结合渠道能力检查。
// normalize 规范化后台输入：渠道应用去空白。
func (l *Listing) normalize() {
	l.ChannelApp = strings.TrimSpace(l.ChannelApp)
	l.Audience.normalize()
}

func (l *Listing) validate() error {
	switch {
	case !l.Status.Valid():
		return invalidListing("上架项状态不合法")
	case l.PriceSource != PriceMerchant && l.PriceSource != PriceChannel:
		return invalidListing("价格来源只能是 merchant 或 channel")
	case l.StartsAt != nil && l.EndsAt != nil && !l.EndsAt.After(*l.StartsAt):
		return invalidListing("下架时间要晚于上架时间")
	}
	if err := l.Audience.validate(listingFields); err != nil {
		return invalidListing("可见范围：" + err.Error())
	}
	switch {
	case l.AmountCents < 0:
		return invalidListing("价格不能小于 0")
	case l.PriceSource == PriceMerchant && l.AmountCents == 0:
		return invalidListing("我方定价的上架项要填价格")
	case l.PriceSource == PriceChannel && len(l.ExternalRef) == 0:
		return invalidListing("渠道定价的上架项要写渠道里的商品标识（external_ref）")
	}
	return nil
}

// ClientContext 是请求商品列表、下单时客户端自报的信息，只决定展示哪些商品和用哪种支付方式，不是安全边界。
type ClientContext struct {
	Platform string
	// OS 是客户端所在的系统（clientenv.OSes），App 由端决定。
	OS      string
	Version string
	// Container 是网页所在的容器（clientenv.ContainerWeChat 等），只对网页端有值。
	Container string
	// Channels 是客户端声明内置了哪些支付 SDK；为空时按平台的默认渠道。
	Channels []string
}

// liveAt 报告上架项在 now 是否已上架并且在上下架时间内。
func (l *Listing) liveAt(now time.Time) bool {
	return l.Status == ListingActive && (l.StartsAt == nil || !now.Before(*l.StartsAt)) && (l.EndsAt == nil || now.Before(*l.EndsAt))
}

// visibleTo 报告上架项在 now 对这个客户端是否可见（不含渠道是否启用、购买资格）。
func (l *Listing) visibleTo(c ClientContext, now time.Time) bool {
	if !l.liveAt(now) {
		return false
	}
	return l.Audience.matchClient(c)
}

// versionParts 取版本号的数字部分：1.2.3-beta+45 → [1 2 3]。不是数字开头时 ok 为 false（Web 的 commit hash）。
func versionParts(v string) ([]int, bool) {
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	if v == "" {
		return nil, false
	}
	parts := strings.Split(v, ".")
	out := make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		out[i] = n
	}
	return out, true
}

func versionValid(v string) bool {
	_, ok := versionParts(v)
	return ok
}

func compareVersions(a, b string) int {
	pa, _ := versionParts(a)
	pb, _ := versionParts(b)
	for i := range max(len(pa), len(pb)) {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// ExternalKey 是渠道商品标识的规范化写法（按键排序的 k=v，以 & 连接）：同一 (渠道, 渠道应用, ExternalKey) 只能有一个
// 上架项。我方定价的渠道没有标识，为空串。
func (l *Listing) ExternalKey() string {
	keys := make([]string, 0, len(l.ExternalRef))
	for k := range l.ExternalRef {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + l.ExternalRef[k]
	}
	return strings.Join(parts, "&")
}
