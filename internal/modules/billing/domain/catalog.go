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

// ProductKind 是商品类型。
type ProductKind string

const (
	ProductSubscription  ProductKind = "subscription"   // 自动续费订阅
	ProductNonRenewing   ProductKind = "non_renewing"   // 一次性时长（月卡、季卡）
	ProductConsumable    ProductKind = "consumable"     // 消耗型商品（加油包、充值等）
	ProductNonConsumable ProductKind = "non_consumable" // 买断
)

func (v ProductKind) Valid() bool {
	switch v {
	case ProductSubscription, ProductNonRenewing, ProductConsumable, ProductNonConsumable:
		return true
	}
	return false
}

// timed 报告商品是不是按周期计算时长的：订阅和月卡。
func (v ProductKind) timed() bool { return v == ProductSubscription || v == ProductNonRenewing }

// ProductStatus 是商品状态：草稿不出现在商品列表里，归档后不能再买。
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

// canBecome 是状态转换规则：草稿可以发布或直接归档；已发布和已归档之间可以互转；任何状态都不能回到草稿（草稿能改权益声明）。
func (v ProductStatus) canBecome(next ProductStatus) bool {
	return v == next || v == ProductDraft || next != ProductDraft
}

// GrantType 是商品给什么。
type GrantType string

const (
	GrantTier    GrantType = "tier"    // 档位：某个档位组里的级别
	GrantFeature GrantType = "feature" // 功能开关
	GrantQuota   GrantType = "quota"   // 额度
)

// BucketKind 是额度桶的种类，扣减时同一时刻到期的桶按这里的先后。商品 quota grant 的 kind 只能是 period、addon、topup；
// bonus、award 由优惠和授予产生，不出现在商品的 grants 里。
type BucketKind string

const (
	BucketPeriod BucketKind = "period" // 订阅、月卡每个额度周期发放的额度，周期结束清零
	BucketBonus  BucketKind = "bonus"  // 优惠赠送：支付成功时按下单时的快照另发的一笔
	BucketAddon  BucketKind = "addon"  // 加油包
	BucketAward  BucketKind = "award"  // 授予（试用、兑换码、运营发放、补偿）发的一次性额度；授予的周期额度仍是 period
	BucketTopup  BucketKind = "topup"  // 充值余额，永不过期
)

// RefundPolicy 是退款成功后这项权益怎么处理，按 grant 声明，取值固定。
type RefundPolicy string

const (
	RefundRevoke          RefundPolicy = "revoke"           // 档位、功能：收回
	RefundKeep            RefundPolicy = "keep"             // 保留
	RefundRevokeRemaining RefundPolicy = "revoke_remaining" // 额度：剩余作废
	RefundProrate         RefundPolicy = "prorate"          // 额度：按退款比例扣减剩余
	RefundRevokeRefunded  RefundPolicy = "revoke_refunded"  // 充值：按退款金额折算的额度扣减剩余
)

// Grant 是商品 grants 里的一项。权益只由商品决定，与价格、优惠、渠道无关。
type Grant struct {
	Type GrantType `json:"type"`
	// Group、Level：tier 用。
	Group string `json:"group,omitempty"`
	Level int    `json:"level,omitempty"`
	// Key：feature、quota 用。
	Key string `json:"key,omitempty"`
	// Duration：消耗型商品上的 feature 的时长，为空表示永久；订阅和月卡的 feature 跟随周期，买断的 feature 永久。
	Duration string `json:"duration,omitempty"`
	// Amount、Kind、Per、ValidFor：quota 用。带 Per 的是每个额度周期发一次（只用于订阅和月卡），否则是一次性的一笔。
	Amount   int64        `json:"amount,omitempty"`
	Kind     BucketKind   `json:"kind,omitempty"`
	Per      string       `json:"per,omitempty"`
	ValidFor string       `json:"valid_for,omitempty"`
	OnRefund RefundPolicy `json:"on_refund,omitempty"`
}

// Requirement 是购买资格：只有在 Group 里的档位不低于 MinTierLevel 的用户能买。
type Requirement struct {
	Group        string `json:"group"`
	MinTierLevel int    `json:"min_tier_level"`
}

// Trial 是商品的免费试用：不付款，按商品的 grants 发放 Duration 这么长。每个用户在一个档位组只能试用一次；其余资格
// （新用户、注册多久以内等）是业务策略，由 Rules 列出的规则决定（Service.AddEligibilityRule），都通过才能试用。
type Trial struct {
	Duration string   `json:"duration"`
	Rules    []string `json:"rules,omitempty"`
}

// Product 是渠道无关的商品。价格不在商品上，在上架项上（同一商品在不同渠道价格不同）。
type Product struct {
	ID          string
	Code        string // 稳定的业务编码，唯一，发布后不能改
	Kind        ProductKind
	Title       string
	Description string
	// Period 是订阅、月卡的计费周期（P1M、P1Y），其它类型为空。
	Period           string
	Grants           []Grant
	PurchaseRequires *Requirement
	// Trial 为空表示没有免费试用；只有订阅和月卡能设。
	Trial     *Trial
	Status    ProductStatus
	Version   int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Tier 返回商品授予的档位：订阅和月卡恰好有一个 tier grant，其它类型没有。订阅组就是档位组，商品上不另存一份。
func (p *Product) Tier() (group string, level int, ok bool) {
	for _, g := range p.Grants {
		if g.Type == GrantTier {
			return g.Group, g.Level, true
		}
	}
	return "", 0, false
}

var (
	codePattern     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
)

func invalidProduct(msg string) error {
	return errs.New(errs.KindInvalid, "billing_product_invalid", msg)
}

// normalize 补上 grant 的默认值：quota 带 per 的 kind 是 period，否则是 addon；退款策略取各类型的默认值。
func (p *Product) normalize() {
	p.Code = strings.TrimSpace(p.Code)
	p.Title = strings.TrimSpace(p.Title)
	p.Description = strings.TrimSpace(p.Description)
	for i := range p.Grants {
		g := &p.Grants[i]
		switch g.Type {
		case GrantTier, GrantFeature:
			if g.OnRefund == "" {
				g.OnRefund = RefundRevoke
			}
		case GrantQuota:
			if g.Kind == "" {
				g.Kind = BucketAddon
				if g.Per != "" {
					g.Kind = BucketPeriod
				}
			}
			if g.OnRefund == "" {
				g.OnRefund = RefundRevokeRemaining
				if g.Kind == BucketTopup {
					g.OnRefund = RefundRevokeRefunded
				}
			}
		}
	}
}

// validate 检查商品的声明。文案直接显示在后台，说明哪一项、怎么改。
func (p *Product) validate() error {
	switch {
	case !codePattern.MatchString(p.Code):
		return invalidProduct("编码只能是小写字母开头的小写字母、数字、下划线，不超过 64 个字符")
	case p.Title == "" || len([]rune(p.Title)) > 100:
		return invalidProduct("名称不能为空，不超过 100 个字")
	case len([]rune(p.Description)) > 1000:
		return invalidProduct("说明不超过 1000 个字")
	case !p.Kind.Valid():
		return invalidProduct("商品类型不合法")
	case !p.Status.Valid():
		return invalidProduct("商品状态不合法")
	}
	var period Period
	if p.Kind.timed() {
		var err error
		if period, err = ParsePeriod(p.Period); err != nil {
			return invalidProduct("订阅和月卡必须填写计费周期，如 P1M、P1Y")
		}
	} else if p.Period != "" {
		return invalidProduct("只有订阅和月卡有计费周期")
	}
	if len(p.Grants) == 0 {
		return invalidProduct("商品至少要给一项权益声明")
	}
	tiers := 0
	seen := map[string]bool{}
	for i, g := range p.Grants {
		at := "第 " + strconv.Itoa(i+1) + " 项权益："
		switch g.Type {
		case GrantTier:
			tiers++
			if !p.Kind.timed() {
				return invalidProduct(at + "只有订阅和月卡能给档位")
			}
			if !codePattern.MatchString(g.Group) || g.Level < 1 || g.Level > 1000 {
				return invalidProduct(at + "档位要写档位组（小写编码）和 1 到 1000 的级别")
			}
			if g.Key != "" || g.Amount != 0 || g.Duration != "" || g.Per != "" || g.ValidFor != "" || g.Kind != "" {
				return invalidProduct(at + "档位只能写 group、level、on_refund")
			}
			if g.OnRefund != RefundRevoke && g.OnRefund != RefundKeep {
				return invalidProduct(at + "档位的退款策略只能是 revoke 或 keep")
			}
		case GrantFeature:
			if !codePattern.MatchString(g.Key) {
				return invalidProduct(at + "功能开关要写 key（小写编码）")
			}
			if g.Group != "" || g.Level != 0 || g.Amount != 0 || g.Per != "" || g.ValidFor != "" || g.Kind != "" {
				return invalidProduct(at + "功能开关只能写 key、duration、on_refund")
			}
			if g.Duration != "" {
				if p.Kind.timed() {
					return invalidProduct(at + "订阅和月卡的功能开关跟随周期，不能另写 duration")
				}
				if p.Kind == ProductNonConsumable {
					return invalidProduct(at + "买断商品的功能开关必须永久，不能写 duration")
				}
				if _, err := ParsePeriod(g.Duration); err != nil {
					return invalidProduct(at + "duration 要写成 P30D、P1M 这样的时长")
				}
			}
			if g.OnRefund != RefundRevoke && g.OnRefund != RefundKeep {
				return invalidProduct(at + "功能开关的退款策略只能是 revoke 或 keep")
			}
			if seen["feature:"+g.Key] {
				return invalidProduct(at + "同一个功能开关只能写一次")
			}
			seen["feature:"+g.Key] = true
		case GrantQuota:
			if err := p.validateQuota(g, period, at); err != nil {
				return err
			}
			if seen["quota:"+g.Key+":"+string(g.Kind)] {
				return invalidProduct(at + "同一个额度 key 的同一种额度只能写一次")
			}
			seen["quota:"+g.Key+":"+string(g.Kind)] = true
		default:
			return invalidProduct(at + "type 只能是 tier、feature、quota")
		}
	}
	if p.Kind.timed() && tiers != 1 {
		return invalidProduct("订阅和月卡必须恰好有一项档位：订阅组就是档位组")
	}
	if p.Kind == ProductNonConsumable && !slices.ContainsFunc(p.Grants, func(g Grant) bool { return g.Type == GrantFeature }) {
		return invalidProduct("买断商品至少要给一个功能开关：是否已拥有按它的功能开关判断")
	}
	if r := p.PurchaseRequires; r != nil && (!codePattern.MatchString(r.Group) || r.MinTierLevel < 1) {
		return invalidProduct("购买资格要写档位组和不小于 1 的最低档位")
	}
	if t := p.Trial; t != nil {
		if !p.Kind.timed() {
			return invalidProduct("只有订阅和月卡能设免费试用")
		}
		if _, err := ParsePeriod(t.Duration); err != nil {
			return invalidProduct("免费试用要写时长，如 P7D")
		}
		if err := validateRules(t.Rules); err != nil {
			return invalidProduct("免费试用的" + err.Error())
		}
	}
	return nil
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

func (p *Product) validateQuota(g Grant, period Period, at string) error {
	if !codePattern.MatchString(g.Key) || g.Amount <= 0 {
		return invalidProduct(at + "额度要写 key（小写编码）和大于 0 的数量")
	}
	if g.Group != "" || g.Level != 0 || g.Duration != "" {
		return invalidProduct(at + "额度只能写 key、amount、kind、per、valid_for、on_refund")
	}
	if g.Per == "" && p.Kind.timed() {
		return invalidProduct(at + "订阅和月卡的额度只能按周期发放（写 per）；一次性额度请做成加油包单独卖")
	}
	if g.Per != "" {
		per, err := ParsePeriod(g.Per)
		if err != nil {
			return invalidProduct(at + "per 要写成 P1M 这样的额度周期")
		}
		if !p.Kind.timed() {
			return invalidProduct(at + "按周期发放的额度（per）只用于订阅和月卡")
		}
		if !per.Divides(period) {
			return invalidProduct(at + "计费周期必须是额度周期的整数倍，并且同为按月计或同为按天计，如 P1Y 配 P1M、P28D 配 P7D")
		}
		if g.Kind != BucketPeriod || g.ValidFor != "" {
			return invalidProduct(at + "按周期发放的额度 kind 是 period，周期结束清零，不能写 valid_for")
		}
		if g.OnRefund != RefundRevokeRemaining && g.OnRefund != RefundProrate && g.OnRefund != RefundKeep {
			return invalidProduct(at + "额度的退款策略只能是 revoke_remaining、prorate 或 keep")
		}
		return nil
	}
	switch g.Kind {
	case BucketAddon:
		if g.ValidFor != "" {
			if _, err := ParsePeriod(g.ValidFor); err != nil {
				return invalidProduct(at + "valid_for 要写成 P30D 这样的有效期，不填表示永久")
			}
		}
		if g.OnRefund != RefundRevokeRemaining && g.OnRefund != RefundProrate && g.OnRefund != RefundKeep {
			return invalidProduct(at + "额度的退款策略只能是 revoke_remaining、prorate 或 keep")
		}
	case BucketTopup:
		if p.Kind != ProductConsumable {
			return invalidProduct(at + "充值只能是消耗型商品")
		}
		if g.ValidFor != "" {
			return invalidProduct(at + "充值余额永不过期，不能写 valid_for")
		}
		if g.OnRefund != RefundRevokeRefunded {
			return invalidProduct(at + "充值的退款策略固定为 revoke_refunded")
		}
	default:
		return invalidProduct(at + "一次性额度的 kind 只能是 addon 或 topup")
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

// Audience 是上架项对哪些端可见。空的列表表示不限。
type Audience struct {
	Platforms  []string `json:"platforms,omitempty"`
	OS         []string `json:"os,omitempty"`
	MinVersion string   `json:"min_version,omitempty"`
	MaxVersion string   `json:"max_version,omitempty"`
	Regions    []string `json:"regions,omitempty"`
}

// Price 是上架项在一个币种上的价格，金额是最小货币单位。
type Price struct {
	Currency    string
	AmountCents int64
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
	Audience    Audience
	StartsAt    *time.Time
	EndsAt      *time.Time
	Sort        int
	Status      ListingStatus
	Prices      []Price
	Version     int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func invalidListing(msg string) error {
	return errs.New(errs.KindInvalid, "billing_listing_invalid", msg)
}

// validate 检查上架项本身；渠道是否存在、能不能卖这类商品由 Service 结合渠道能力检查。
// normalize 规范化后台输入：渠道应用去空白，币种转大写并排序，地区转成客户端上报的大写代码。
func (l *Listing) normalize() {
	l.ChannelApp = strings.TrimSpace(l.ChannelApp)
	l.Audience.Regions = normalizeRegions(l.Audience.Regions)
	for i := range l.Prices {
		l.Prices[i].Currency = strings.ToUpper(strings.TrimSpace(l.Prices[i].Currency))
	}
	slices.SortFunc(l.Prices, func(a, b Price) int { return strings.Compare(a.Currency, b.Currency) })
}

func (l *Listing) validate() error {
	switch {
	case !l.Status.Valid():
		return invalidListing("上架项状态不合法")
	case l.PriceSource != PriceMerchant && l.PriceSource != PriceChannel:
		return invalidListing("价格来源只能是 merchant 或 channel")
	case l.StartsAt != nil && l.EndsAt != nil && !l.EndsAt.After(*l.StartsAt):
		return invalidListing("下架时间要晚于上架时间")
	case l.Audience.MinVersion != "" && !versionValid(l.Audience.MinVersion),
		l.Audience.MaxVersion != "" && !versionValid(l.Audience.MaxVersion):
		return invalidListing("版本范围要写成 1.2.3 这样的数字版本号")
	}
	if l.PriceSource == PriceMerchant && len(l.Prices) == 0 {
		return invalidListing("我方定价的上架项至少要有一个币种的价格")
	}
	if l.PriceSource == PriceChannel && len(l.ExternalRef) == 0 {
		return invalidListing("渠道定价的上架项要写渠道里的商品标识（external_ref）")
	}
	seen := map[string]bool{}
	for _, p := range l.Prices {
		if !currencyPattern.MatchString(p.Currency) || p.AmountCents <= 0 {
			return invalidListing("价格要写三位大写币种代码和大于 0 的金额（最小货币单位）")
		}
		if seen[p.Currency] {
			return invalidListing("同一个币种只能有一个价格")
		}
		seen[p.Currency] = true
	}
	return nil
}

// Price 返回指定币种的价格；currency 为空时取唯一的那个币种。
func (l *Listing) Price(currency string) (Price, bool) {
	if currency == "" && len(l.Prices) == 1 {
		return l.Prices[0], true
	}
	for _, p := range l.Prices {
		if p.Currency == currency {
			return p, true
		}
	}
	return Price{}, false
}

// ClientContext 是请求商品列表、下单时客户端自报的信息，只决定展示哪些商品，不是安全边界。
type ClientContext struct {
	Platform string
	OS       string
	Version  string
	Region   string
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
	a := l.Audience
	if len(a.Platforms) > 0 && !slices.Contains(a.Platforms, c.Platform) {
		return false
	}
	if len(a.OS) > 0 && !slices.Contains(a.OS, c.OS) {
		return false
	}
	if len(a.Regions) > 0 && !slices.Contains(a.Regions, c.Region) {
		return false
	}
	if a.MinVersion != "" || a.MaxVersion != "" {
		if !versionValid(c.Version) {
			return false
		}
		if a.MinVersion != "" && compareVersions(c.Version, a.MinVersion) < 0 {
			return false
		}
		if a.MaxVersion != "" && compareVersions(c.Version, a.MaxVersion) > 0 {
			return false
		}
	}
	return true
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

// normalizeRegions 把地区转成大写代码、去掉空项和重复，与客户端上报的地区（ClientContext.Region）同一种写法。
func normalizeRegions(regions []string) []string {
	if len(regions) == 0 {
		return regions
	}
	out := make([]string, 0, len(regions))
	for _, r := range regions {
		if r = strings.ToUpper(strings.TrimSpace(r)); r != "" {
			out = append(out, r)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
