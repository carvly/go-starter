package domain

import (
	"math/bits"
	"strings"
	"time"

	"app.local/internal/kit/errs"
)

// Meter 是计量项：业务模块只上报用了多少（计量项 + 数量），扣多少额度由 billing 按费率计算，调价不用改业务代码。
type Meter struct {
	// Code 发布后不能改，业务模块的用量事件按它上报，如 chat_tokens。
	Code string
	Name string
	// Unit 是业务上报数量（UsageRecorded.Quantity）的单位，只用于展示，如"次""张"；"每千个"由 Rate.PerUnits 表达。
	Unit string
	// QuotaKey 是扣哪种额度，如 credits。
	QuotaKey string
	// TierGroup 是按哪个档位组选专属费率；为空表示只有通用费率。
	TierGroup string
	Version   int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

func invalidMeter(msg string) error {
	return errs.New(errs.KindInvalid, "billing_meter_invalid", msg)
}

func (m *Meter) normalize() {
	m.Name = strings.TrimSpace(m.Name)
	m.Unit = strings.TrimSpace(m.Unit)
}

func (m *Meter) validate() error {
	switch {
	case !codePattern.MatchString(m.Code):
		return invalidMeter("编码只能是小写字母开头的小写字母、数字、下划线，不超过 64 个字符")
	case m.Name == "" || len([]rune(m.Name)) > 50:
		return invalidMeter("名称不能为空，不超过 50 个字")
	case m.Unit == "" || len([]rune(m.Unit)) > 20:
		return invalidMeter("单位不能为空，不超过 20 个字")
	case !codePattern.MatchString(m.QuotaKey):
		return invalidMeter("额度 key 要写小写编码，如 credits")
	case m.TierGroup != "" && !codePattern.MatchString(m.TierGroup):
		return invalidMeter("档位组要写小写编码，如 plan")
	}
	return nil
}

// Rate 是计量项的一个费率版本：每 PerUnits 个单位扣减 Credits 额度。只追加不修改：调价就是新增一条 EffectiveFrom
// 在未来的费率，已扣的用量不重算。
type Rate struct {
	ID        string
	MeterCode string
	// TierLevel 为空是通用费率；有值时只用于计量项档位组里这个级别的用户。
	TierLevel     *int
	Credits       int64
	PerUnits      int64
	EffectiveFrom time.Time
	CreatedAt     time.Time
}

func (r *Rate) validate() error {
	switch {
	case r.Credits < 0 || r.Credits > 1_000_000_000:
		return invalidMeter("每次扣减的额度要在 0 到 10 亿之间")
	case r.PerUnits < 1 || r.PerUnits > 1_000_000_000:
		return invalidMeter("计价单位数要在 1 到 10 亿之间")
	case r.TierLevel != nil && (*r.TierLevel < 1 || *r.TierLevel > 1000):
		return invalidMeter("专属费率的档位级别要在 1 到 1000 之间")
	}
	return nil
}

// price 是 quantity 个单位扣多少额度：⌈quantity × Credits / PerUnits⌉。每笔用量单独向上取整，不跨用量累计小数，
// 每笔扣减都能独立复算。结果超出 int64 时返回 false。
func (r *Rate) price(quantity int64) (int64, bool) {
	hi, lo := bits.Mul64(uint64(quantity), uint64(r.Credits))
	if hi >= uint64(r.PerUnits) {
		return 0, false
	}
	q, rem := bits.Div64(hi, lo, uint64(r.PerUnits))
	if rem > 0 {
		q++
	}
	if q > 1<<63-1 {
		return 0, false
	}
	return int64(q), true
}

// pickRate 选 at 时生效的费率：EffectiveFrom ≤ at 中最新的一条；用户在 at 时的档位有专属费率就用专属的。
func pickRate(rates []*Rate, level int, at time.Time) *Rate {
	var general, special *Rate
	for _, r := range rates {
		if r.EffectiveFrom.After(at) {
			continue
		}
		switch {
		case r.TierLevel == nil:
			if general == nil || r.EffectiveFrom.After(general.EffectiveFrom) {
				general = r
			}
		case *r.TierLevel == level:
			if special == nil || r.EffectiveFrom.After(special.EffectiveFrom) {
				special = r
			}
		}
	}
	if special != nil {
		return special
	}
	return general
}

// multiply 是金额或额度乘以件数，两个乘数都不能为负；结果超过 2^62（留出余量，加总时也不会溢出）时返回 false。下单金额、
// 一次性额度共用，以后的优惠、补差价也用它。
func multiply(a, b int64) (int64, bool) {
	if a < 0 || b < 0 {
		return 0, false
	}
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	if hi != 0 || lo > 1<<62 {
		return 0, false
	}
	return int64(lo), true
}

// GrantKeys 是商品权益声明里出现过的额度 key 和档位组。计量项只能引用它们：写错的 key 不会报错，只会让用量永远扣不到额度。
type GrantKeys struct {
	QuotaKeys  []string
	TierGroups []string
}
