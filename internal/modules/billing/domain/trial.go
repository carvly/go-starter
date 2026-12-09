package domain

import (
	"strings"
	"time"

	"app.local/internal/kit/errs"
)

// TrialStatus 是免费试用的状态：停用后不能再领，已领取的不受影响。
type TrialStatus string

const (
	TrialActive   TrialStatus = "active"
	TrialInactive TrialStatus = "inactive"
)

// Trial 是一个档位组的免费试用：不付款，按 ProductID 的 grants 发放 Duration 这么长。用户试用的是档位组里的一级，商品只
// 提供发放内容（可以是在售商品，也可以是只用于试用、没有上架项的商品）。每个档位组最多一份启用的试用，每个用户在一个档位
// 组只能试用一次（含已收回的）；其余资格（新用户等）是业务策略，写成 Conditions 的规则（只允许规则）。
type Trial struct {
	ID string
	// TierGroup 由 ProductID 的档位项推出，保存时写入：已发布商品的权益不能改，所以它不会和商品不一致。
	TierGroup  string
	ProductID  string
	Duration   string
	Conditions Conditions
	Status     TrialStatus
	Version    int64
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func invalidTrial(msg string) error {
	return errs.New(errs.KindInvalid, "billing_trial_invalid", msg)
}

func (t *Trial) normalize() {
	t.ProductID = strings.ToLower(strings.TrimSpace(t.ProductID))
	t.Duration = strings.TrimSpace(t.Duration)
	t.Conditions.normalize()
}

// validate 检查试用自己的字段；内容商品和资格规则由 Service 检查。
func (t *Trial) validate() error {
	if _, err := ParsePeriod(t.Duration); err != nil {
		return invalidTrial("试用要写时长，如 P3D")
	}
	if t.Status != TrialActive && t.Status != TrialInactive {
		return invalidTrial("状态只能是 active 或 inactive")
	}
	if err := t.Conditions.validate(trialFields); err != nil {
		return invalidTrial(err.Error())
	}
	return nil
}

// TrialOffer 是用户现在能领的一份试用：试用、它的内容商品和试用的级别。
type TrialOffer struct {
	Trial   *Trial
	Product *Product
	Level   int
}
