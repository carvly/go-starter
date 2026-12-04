package domain

import (
	"fmt"
	"slices"
	"strings"
)

// Definition 是业务在代码里使用、由组合根登记的一个名字（功能、额度、资格规则等）：代码按 Name 判断和上报，
// 后台给运营看 Title、Description，配置商品、优惠、计量项时只能从登记过的名字里选。
type Definition struct {
	// Name 是代码里用的名字，小写字母开头的小写字母、数字、下划线，如 export_pdf。
	Name string
	// Title 是运营看到的名称，如"导出 PDF"。
	Title string
	// Description 补充 Title 说不清的口径，可以为空。
	Description string
}

// TierGroupDefinition 是档位组（如 plan）和业务认的级别：业务代码按级别数字判断（TierLevel），后台显示级别名称。
type TierGroupDefinition struct {
	Definition
	Levels []TierLevelDefinition
}

// TierLevelDefinition 是档位组里的一级，Level 越大级别越高，如 1 基础版、2 专业版。
type TierLevelDefinition struct {
	Level int
	Title string
}

// MeterDefinition 是计量项：业务按 Name 上报用量，billing 按后台设置的价格换算成额度扣减。扣哪种额度、按哪个档位组
// 定专属价格决定了已扣用量的含义，由开发登记、发版才能改；价格由运营在后台随时调整。
type MeterDefinition struct {
	Definition
	// Unit 是上报数量的单位，如"次""token"。
	Unit string
	// Quota 是扣哪种额度，必须是已登记的额度。
	Quota string
	// TierGroup 非空时，运营可以给这个档位组的各级别设专属价格；必须是已登记的档位组。
	TierGroup string
}

// Definitions 是登记过的全部名字，各类按登记顺序。Platforms、OS 是条件能选的端、小程序所在系统，是 billing 内置的
// 固定清单，Name 和客户端上报的取值一致。
type Definitions struct {
	Features         []Definition
	Quotas           []Definition
	TierGroups       []TierGroupDefinition
	Meters           []MeterDefinition
	EligibilityRules []Definition
	Platforms        []Definition
	OS               []Definition
}

type definitions struct {
	list  Definitions
	rules map[string]EligibilityRule
}

func newDefinitions() definitions {
	return definitions{rules: map[string]EligibilityRule{}}
}

// 条件能选的端、小程序所在系统是固定清单，不由业务登记：端是 starter 客户端上报的 X-Client-Platform，系统是标准取值，
// 后台只需要它们的中文名称。
var (
	audiencePlatforms = []Definition{
		{Name: "android", Title: "安卓 App"}, {Name: "ios", Title: "iOS App"}, {Name: "harmonyos", Title: "鸿蒙 App"},
		{Name: "web", Title: "网页"}, {Name: "wechat-miniprogram", Title: "微信小程序"},
	}
	audienceOS = []Definition{{Name: "ios", Title: "iOS"}, {Name: "android", Title: "安卓"}, {Name: "ohos", Title: "鸿蒙"}}
)

func findDef[T any](items []T, name string, nameOf func(T) string) (T, bool) {
	for _, v := range items {
		if nameOf(v) == name {
			return v, true
		}
	}
	var zero T
	return zero, false
}

func defName(d Definition) string                { return d.Name }
func tierGroupName(d TierGroupDefinition) string { return d.Name }
func meterName(d MeterDefinition) string         { return d.Name }

// mustValid 检查登记的名字；登记错误是组合根的错误，直接 panic。
func mustValid(kind string, d Definition, taken bool) {
	if !codePattern.MatchString(d.Name) || strings.TrimSpace(d.Title) == "" {
		panic(fmt.Sprintf("billing: %s needs a lowercase code name and a title: %q", kind, d.Name))
	}
	if taken {
		panic(fmt.Sprintf("billing: %s registered twice: %s", kind, d.Name))
	}
}

// AddFeature 登记一个功能开关的名字。以下 Add* 都必须在服务开始处理请求前登记完；同名重复登记、缺名称直接 panic。
func (s *Service) AddFeature(d Definition) {
	_, taken := findDef(s.defs.list.Features, d.Name, defName)
	mustValid("feature", d, taken)
	s.defs.list.Features = append(s.defs.list.Features, d)
}

// AddQuota 登记一种额度的名字。
func (s *Service) AddQuota(d Definition) {
	_, taken := findDef(s.defs.list.Quotas, d.Name, defName)
	mustValid("quota", d, taken)
	s.defs.list.Quotas = append(s.defs.list.Quotas, d)
}

// AddTierGroup 登记一个档位组和它的级别，级别在 1 到 1000 之间，不能重复，每级都要有名称。
func (s *Service) AddTierGroup(d TierGroupDefinition) {
	_, taken := findDef(s.defs.list.TierGroups, d.Name, tierGroupName)
	mustValid("tier group", d.Definition, taken)
	if len(d.Levels) == 0 {
		panic("billing: tier group needs levels: " + d.Name)
	}
	seen := map[int]bool{}
	for _, l := range d.Levels {
		if l.Level < 1 || l.Level > 1000 || seen[l.Level] || strings.TrimSpace(l.Title) == "" {
			panic(fmt.Sprintf("billing: tier group %s: level must be 1..1000, unique, with a title: %+v", d.Name, l))
		}
		seen[l.Level] = true
	}
	d.Levels = slices.Clone(d.Levels)
	slices.SortFunc(d.Levels, func(a, b TierLevelDefinition) int { return a.Level - b.Level })
	s.defs.list.TierGroups = append(s.defs.list.TierGroups, d)
}

// AddMeter 登记一个计量项，Unit、Quota 必填。Quota、TierGroup 引用的额度和档位组要先登记。
func (s *Service) AddMeter(d MeterDefinition) {
	_, taken := findDef(s.defs.list.Meters, d.Name, meterName)
	mustValid("meter", d.Definition, taken)
	if strings.TrimSpace(d.Unit) == "" {
		panic("billing: meter needs a unit: " + d.Name)
	}
	if s.requireQuota(d.Quota) != nil {
		panic(fmt.Sprintf("billing: meter %s deducts quota %q, register the quota first", d.Name, d.Quota))
	}
	if d.TierGroup != "" {
		if _, err := s.requireTierGroup(d.TierGroup); err != nil {
			panic(fmt.Sprintf("billing: meter %s prices by tier group %q, register the tier group first", d.Name, d.TierGroup))
		}
	}
	s.defs.list.Meters = append(s.defs.list.Meters, d)
}

// AddEligibilityRule 登记一条业务的资格规则。商品的免费试用、优惠按名字引用它。
func (s *Service) AddEligibilityRule(d Definition, rule EligibilityRule) {
	_, taken := s.defs.rules[d.Name]
	mustValid("eligibility rule", d, taken)
	if rule == nil {
		panic("billing: eligibility rule needs a function: " + d.Name)
	}
	s.defs.rules[d.Name] = rule
	s.defs.list.EligibilityRules = append(s.defs.list.EligibilityRules, d)
}

// Definitions 是登记过的全部名字（后台配置时从中选择、展示名称）。
func (s *Service) Definitions() Definitions {
	l := s.defs.list
	return Definitions{
		Features: slices.Clone(l.Features), Quotas: slices.Clone(l.Quotas), TierGroups: slices.Clone(l.TierGroups),
		Meters: slices.Clone(l.Meters), EligibilityRules: slices.Clone(l.EligibilityRules),
		Platforms: slices.Clone(audiencePlatforms), OS: slices.Clone(audienceOS),
	}
}

// 下面的 require* 检查后台保存的配置引用的名字都登记过。返回的文字会给运营看到：正常操作只能从列表里选，
// 出错只会是开发后来停用了这个名字。

func unregistered(what, name string) error {
	return fmt.Errorf("%s %s 已停用（开发没有登记），请重新选择", what, name)
}

func (s *Service) requireFeature(name string) error {
	if _, ok := findDef(s.defs.list.Features, name, defName); !ok {
		return unregistered("功能", name)
	}
	return nil
}

func (s *Service) requireQuota(name string) error {
	if _, ok := findDef(s.defs.list.Quotas, name, defName); !ok {
		return unregistered("额度", name)
	}
	return nil
}

func (s *Service) requireTierGroup(name string) (TierGroupDefinition, error) {
	g, ok := findDef(s.defs.list.TierGroups, name, tierGroupName)
	if !ok {
		return g, unregistered("档位组", name)
	}
	return g, nil
}

func (s *Service) requireTier(group string, level int) error {
	g, err := s.requireTierGroup(group)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(g.Levels, func(l TierLevelDefinition) bool { return l.Level == level }) {
		return fmt.Errorf("档位组 %s 没有第 %d 级，请重新选择", g.Title, level)
	}
	return nil
}

func (s *Service) requireMeter(name string) (MeterDefinition, error) {
	m, ok := findDef(s.defs.list.Meters, name, meterName)
	if !ok {
		return m, unregistered("计量项", name)
	}
	return m, nil
}

// mustRegistered 是业务代码（经组合根适配器）查询、上报时用到的名字必须已登记：没登记说明开发漏了登记，运营也就没法
// 在后台配置它，直接报错让开发在第一次调用时发现。
func mustRegistered(kind, name string, ok bool) error {
	if ok {
		return nil
	}
	return fmt.Errorf("%w: %s %q, add it to the business capability list (internal/app/capabilities_billing.go)", ErrUnregistered, kind, name)
}

// requireRules 检查引用的资格规则都已登记：引用了没登记的规则，资格永远判断不了。
func (s *Service) requireRules(rules []string) error {
	for _, r := range rules {
		if _, ok := s.defs.rules[r]; !ok {
			return unregistered("条件", r)
		}
	}
	return nil
}

// requireGrants 检查商品权益引用的档位组和级别、功能、额度都登记过。
func (s *Service) requireGrants(grants []Grant) error {
	for i, g := range grants {
		var err error
		switch g.Type {
		case GrantTier:
			err = s.requireTier(g.Group, g.Level)
		case GrantFeature:
			err = s.requireFeature(g.Key)
		case GrantQuota:
			err = s.requireQuota(g.Key)
		}
		if err != nil {
			return fmt.Errorf("第 %d 项权益：%w", i+1, err)
		}
	}
	return nil
}
