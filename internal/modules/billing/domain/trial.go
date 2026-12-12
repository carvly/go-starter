package domain

import (
	"strings"
	"time"

	"app.local/internal/kit/errs"
)

// Trial 是全项目一份的免费试用设置：给哪一级、多长、资格规则、启用与否。只给现在没有会员、没有订阅、没领过的用户，
// 所以试用总是立即生效、从不排队；每人一次（含已收回的）由唯一索引保证。
type Trial struct {
	Enabled  bool
	Level    int
	Duration string
	// Conditions 只允许资格规则（新用户等业务策略）。
	Conditions Conditions
	// Version 是后台编辑的乐观锁版本，从没保存过时为 0。
	Version   int64
	UpdatedAt time.Time
}

func invalidTrial(msg string) error {
	return errs.New(errs.KindInvalid, "billing_trial_invalid", msg)
}

func (t *Trial) normalize() {
	t.Duration = strings.TrimSpace(t.Duration)
	t.Conditions.normalize()
}

// validate 检查试用自己的字段；级别和资格规则有没有登记由 Service 检查。没启用、也没填时长的设置可以保存（先关掉）。
func (t *Trial) validate() error {
	if t.Enabled || t.Duration != "" {
		if _, err := parseDuration(t.Duration); err != nil {
			return invalidTrial("试用的" + err.Error())
		}
	}
	if err := t.Conditions.validate(trialFields); err != nil {
		return invalidTrial(err.Error())
	}
	return nil
}
