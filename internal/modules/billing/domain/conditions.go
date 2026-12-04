package domain

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// Conditions 是“谁能看到、买到、用到”的条件，上架项的可见范围、商品的购买资格和试用、优惠共用这一种写法，各处只允许
// 其中一部分（ConditionFields）。空的项不限，写了的都要满足：
//   - 客户端：端、小程序所在系统、版本范围，由客户端自报，只决定展示，不是安全边界；
//   - 档位：用户在某个档位组的当前级别不低于 MinTier；
//   - 规则：业务登记的资格规则（新用户、老用户召回等，Service.AddEligibilityRule），依次判断。
//
// 地区不在这里：客户端自报的地区不可信，真要按地区限制时，业务登记一条用可信依据（IP、账号注册地）判断的规则。
type Conditions struct {
	Platforms  []string     `json:"platforms,omitempty"`
	OS         []string     `json:"os,omitempty"`
	MinVersion string       `json:"min_version,omitempty"`
	MaxVersion string       `json:"max_version,omitempty"`
	MinTier    *Requirement `json:"min_tier,omitempty"`
	Rules      []string     `json:"rules,omitempty"`
}

// Requirement 是档位条件：用户在 Group 里的当前级别不低于 MinTierLevel。
type Requirement struct {
	Group        string `json:"group"`
	MinTierLevel int    `json:"min_tier_level"`
}

// ConditionFields 是一处用途允许写的条件。
type ConditionFields uint8

const (
	// FieldsClient 是端、系统、版本。
	FieldsClient ConditionFields = 1 << iota
	// FieldsTier 是 MinTier。
	FieldsTier
	// FieldsRules 是业务规则。
	FieldsRules
)

// 各处允许的条件。上架项只能按客户端过滤：商品列表要逐条判断，不能每条都调用业务规则。
const (
	listingFields   = FieldsClient
	purchaseFields  = FieldsTier | FieldsRules
	trialFields     = FieldsRules
	promotionFields = FieldsClient | FieldsTier | FieldsRules
)

func (c *Conditions) normalize() {
	for _, list := range []*[]string{&c.Platforms, &c.OS, &c.Rules} {
		if len(*list) == 0 {
			*list = nil
			continue
		}
		out := (*list)[:0]
		for _, v := range *list {
			if v = strings.TrimSpace(v); v != "" {
				out = append(out, v)
			}
		}
		slices.Sort(out)
		*list = slices.Compact(out)
	}
	c.MinVersion, c.MaxVersion = strings.TrimSpace(c.MinVersion), strings.TrimSpace(c.MaxVersion)
}

func (c Conditions) hasClient() bool {
	return len(c.Platforms) > 0 || len(c.OS) > 0 || c.MinVersion != "" || c.MaxVersion != ""
}

// validate 检查条件的写法和这处用途允许写哪些；名字有没有登记由 Service.requireConditions 检查。返回的文字给运营看。
func (c Conditions) validate(allowed ConditionFields) error {
	switch {
	case allowed&FieldsClient == 0 && c.hasClient():
		return fmt.Errorf("这里不能限定端、系统或版本")
	case allowed&FieldsTier == 0 && c.MinTier != nil:
		return fmt.Errorf("这里不能限定会员级别")
	case allowed&FieldsRules == 0 && len(c.Rules) > 0:
		return fmt.Errorf("这里不能设条件规则")
	case c.MinVersion != "" && !versionValid(c.MinVersion), c.MaxVersion != "" && !versionValid(c.MaxVersion):
		return fmt.Errorf("版本范围要写成 1.2.3 这样的数字版本号")
	case c.MinVersion != "" && c.MaxVersion != "" && compareVersions(c.MinVersion, c.MaxVersion) > 0:
		return fmt.Errorf("最低版本不能高于最高版本")
	case c.MinTier != nil && (!codePattern.MatchString(c.MinTier.Group) || c.MinTier.MinTierLevel < 1):
		return fmt.Errorf("会员级别条件要写档位组和不小于 1 的级别")
	}
	return validateRules(c.Rules)
}

// requireConditions 检查条件引用的端、系统、档位、规则都可选或已登记。
func (s *Service) requireConditions(c Conditions) error {
	for _, l := range []struct {
		what   string
		values []string
		list   []Definition
	}{{"端", c.Platforms, audiencePlatforms}, {"小程序所在系统", c.OS, audienceOS}} {
		for _, v := range l.values {
			if _, ok := findDef(l.list, v, defName); !ok {
				return fmt.Errorf("%s %s 不在可选范围内，请重新选择", l.what, v)
			}
		}
	}
	if t := c.MinTier; t != nil {
		if err := s.requireTier(t.Group, t.MinTierLevel); err != nil {
			return fmt.Errorf("会员级别：%w", err)
		}
	}
	return s.requireRules(c.Rules)
}

// matchClient 报告客户端是否满足端、系统、版本条件。限定了版本而客户端没报或报的不是数字版本（如网页的 commit hash）时不满足。
func (c Conditions) matchClient(client ClientContext) bool {
	if len(c.Platforms) > 0 && !slices.Contains(c.Platforms, client.Platform) {
		return false
	}
	if len(c.OS) > 0 && !slices.Contains(c.OS, client.OS) {
		return false
	}
	if c.MinVersion == "" && c.MaxVersion == "" {
		return true
	}
	if !versionValid(client.Version) {
		return false
	}
	return (c.MinVersion == "" || compareVersions(client.Version, c.MinVersion) >= 0) &&
		(c.MaxVersion == "" || compareVersions(client.Version, c.MaxVersion) <= 0)
}

// satisfied 依次判断客户端、档位、业务规则，全部满足才算满足。h 是用户当前的持有（档位级别）。
func (s *Service) satisfied(ctx context.Context, c Conditions, q EligibilityQuery, h *holdings) (bool, error) {
	if !c.matchClient(q.Client) {
		return false, nil
	}
	if t := c.MinTier; t != nil && h.tiers[t.Group].Level < t.MinTierLevel {
		return false, nil
	}
	return s.eligible(ctx, c.Rules, q)
}
