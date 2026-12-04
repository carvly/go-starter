package domain

import (
	"math/bits"
	"slices"
	"time"

	"app.local/internal/kit/errs"
)

func invalidMeter(msg string) error {
	return errs.New(errs.KindInvalid, "billing_meter_invalid", msg)
}

// Rate 是计量项（MeterDefinition）的一个费率版本：每 PerUnits 个单位扣减 Credits 额度。只追加不修改：调价就是新增一条 EffectiveFrom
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

// currentRates 是 at 时生效的费率：通用的一条，加上每个设了专属费率的级别各一条（级别从低到高）。
func currentRates(rates []*Rate, at time.Time) []*Rate {
	var levels []int
	for _, r := range rates {
		if r.TierLevel != nil && !slices.Contains(levels, *r.TierLevel) {
			levels = append(levels, *r.TierLevel)
		}
	}
	slices.Sort(levels)
	var out []*Rate
	if r := pickRate(rates, 0, at); r != nil && r.TierLevel == nil {
		out = append(out, r)
	}
	for _, l := range levels {
		if r := pickRate(rates, l, at); r != nil && r.TierLevel != nil {
			out = append(out, r)
		}
	}
	return out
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
