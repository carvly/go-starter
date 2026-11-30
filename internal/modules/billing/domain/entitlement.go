package domain

import (
	"slices"
	"time"

	"app.local/internal/modules/billing/events"
)

// 权益的种类，与事件里的取值相同。
const (
	EntitlementTier    = events.EntitlementTier
	EntitlementFeature = events.EntitlementFeature
)

// Segment 是一段档位或功能开关的有效时段。不变量是**不改已经过去的部分**：不原地改级别，级别变化时截断旧时段、插入
// 新时段；升级、退款收回把 ends_at 截到不早于当前时刻，还没开始的时段（首尾相接续上的卡）直接删除；续费只延长 ends_at。
// 所以任何过去时刻的档位都能复算（计价按用量发生时刻的档位选费率依赖这一点）。
type Segment struct {
	ID     string
	UserID string
	// Type 是 tier 或 feature；Name 是档位组或功能 key；Level 是档位级别，功能开关为 1。
	Type       string
	Name       string
	Level      int
	SourceType SourceType
	SourceID   string
	// ProductID 是发放它的商品：买断商品是否已拥有按它判断，收回时按它找对应的 grant。
	ProductID string
	// CardID 只对升级叠加的时段有值：它依附的那张卡（月卡订单），随这张卡收回、前移。
	CardID   string
	StartsAt time.Time
	// EndsAt 为空表示永久（买断的功能开关）。
	EndsAt    *time.Time
	CreatedAt time.Time
}

func (s *Segment) covers(t time.Time) bool {
	return !t.Before(s.StartsAt) && (s.EndsAt == nil || t.Before(*s.EndsAt))
}

// levelAt 是 t 时刻的有效级别：覆盖 t 的时段里最高的级别，没有时为 0。
func levelAt(segs []*Segment, t time.Time) int {
	level := 0
	for _, s := range segs {
		if s.covers(t) && s.Level > level {
			level = s.Level
		}
	}
	return level
}

// effectiveAt 是 now 时刻的有效级别和它保持到什么时候（下一次变化的时刻，之后不再变化时为 nil）。快照、读接口都用它。
func effectiveAt(segs []*Segment, now time.Time) (int, *time.Time) {
	return levelAt(segs, now), nextChange(segs, now)
}

// nextChange 是 now 之后有效级别第一次变化的时刻；之后不会再变时返回 nil。
func nextChange(segs []*Segment, now time.Time) *time.Time {
	var points []time.Time
	for _, s := range segs {
		if s.StartsAt.After(now) {
			points = append(points, s.StartsAt)
		}
		if s.EndsAt != nil && s.EndsAt.After(now) {
			points = append(points, *s.EndsAt)
		}
	}
	slices.SortFunc(points, func(a, b time.Time) int { return a.Compare(b) })
	current := levelAt(segs, now)
	for _, p := range points {
		if levelAt(segs, p) != current {
			return &p
		}
	}
	return nil
}

// chainStart 是一段新的非订阅时长（月卡、限时功能、授予）的起点：和用户已有的同级、可以首尾相接的时段
// （SourceType.chains）相接，从其中最晚的结束时间开始；没有时从 now 开始。不同级的时段并行，有效级别取最高。
func chainStart(segs []*Segment, level int, now time.Time) time.Time {
	start := now
	for _, s := range segs {
		if s.SourceType.chains() && s.Level == level && s.EndsAt != nil && s.EndsAt.After(start) {
			start = *s.EndsAt
		}
	}
	return start
}

// EntitlementState 是 (用户, 种类, 名字) 当前有效结果的快照：读接口直接读它，变化时发布 billing_entitlement_changed。
type EntitlementState struct {
	UserID string
	Type   string
	Name   string
	Level  int
	// ValidUntil 是在没有新数据的情况下，这个结果最晚到什么时候会变；定时任务据此重新计算。为空表示不会因时间而变。
	ValidUntil *time.Time
	// Version 在 Level 每次变化时加 1。
	Version   int64
	UpdatedAt time.Time
}
