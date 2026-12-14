package domain

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"app.local/internal/kit/clientenv"
)

// Definition 是业务在代码里使用、由组合根登记的一个名字（资格规则）：代码按 Name 判断，后台给运营看 Title、Description，
// 配置免费试用、优惠时只能从登记过的名字里选。
type Definition struct {
	// Name 是代码里用的名字，小写字母开头的小写字母、数字、下划线，如 never_paid。
	Name string
	// Title 是运营看到的名称，如"新用户"。
	Title string
	// Description 补充 Title 说不清的口径，可以为空。
	Description string
}

// Level 是会员的一级：Level 越大级别越高，从 1 连续编号；业务代码按级别数字判断（Service.Level），后台和前台显示 Title。
type Level struct {
	Level int
	Title string
}

// MaxLevels 是一个项目最多登记的会员级别数。
const MaxLevels = 3

// Definitions 是登记过的全部名字，各类按登记顺序。Platforms、OS 是条件能选的端、系统，是 billing 内置的固定清单，
// Name 和客户端上报的取值一致。
type Definitions struct {
	Levels           []Level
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

// 条件能选的端、系统是固定清单，不由业务登记：端是 starter 客户端上报的 X-Client-Platform，系统是 clientenv 的统一
// 词表（对网页、App、小程序都生效，App 由端决定），后台只需要它们的中文名称。
var (
	audiencePlatforms = []Definition{
		{Name: "android", Title: "安卓 App"}, {Name: "ios", Title: "iOS App"}, {Name: "harmonyos", Title: "鸿蒙 App"},
		{Name: "web", Title: "网页"}, {Name: "wechat-miniprogram", Title: "微信小程序"},
	}
	audienceOS = []Definition{
		{Name: clientenv.OSIOS, Title: "iOS"}, {Name: clientenv.OSAndroid, Title: "安卓"}, {Name: clientenv.OSHarmonyOS, Title: "鸿蒙"},
		{Name: clientenv.OSWindows, Title: "Windows"}, {Name: clientenv.OSMacOS, Title: "macOS"}, {Name: clientenv.OSLinux, Title: "Linux"},
		{Name: clientenv.OSDevtools, Title: "小程序开发者工具"},
	}
)

func findDef(items []Definition, name string) (Definition, bool) {
	for _, v := range items {
		if v.Name == name {
			return v, true
		}
	}
	return Definition{}, false
}

// SetLevels 登记会员的级别，1 到 MaxLevels 个，从 1 连续编号，每级都要有名称；只能登记一次。必须在服务开始处理请求前
// 登记完，登记错误是组合根的错误，直接 panic。
func (s *Service) SetLevels(levels ...Level) {
	if len(s.defs.list.Levels) > 0 {
		panic("billing: SetLevels called twice")
	}
	if len(levels) == 0 || len(levels) > MaxLevels {
		panic(fmt.Sprintf("billing: register 1 to %d membership levels, got %d", MaxLevels, len(levels)))
	}
	for i, l := range levels {
		if l.Level != i+1 || strings.TrimSpace(l.Title) == "" {
			panic(fmt.Sprintf("billing: membership levels must be numbered 1, 2, 3 in order, each with a title: %+v", levels))
		}
	}
	s.defs.list.Levels = slices.Clone(levels)
}

// AddEligibilityRule 登记一条业务的资格规则。免费试用、优惠按名字引用它。同名重复登记、缺名称 panic。
func (s *Service) AddEligibilityRule(d Definition, rule EligibilityRule) {
	_, taken := s.defs.rules[d.Name]
	if !codePattern.MatchString(d.Name) || strings.TrimSpace(d.Title) == "" {
		panic(fmt.Sprintf("billing: eligibility rule needs a lowercase code name and a title: %q", d.Name))
	}
	if taken {
		panic("billing: eligibility rule registered twice: " + d.Name)
	}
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
		Levels: slices.Clone(l.Levels), EligibilityRules: slices.Clone(l.EligibilityRules),
		Platforms: slices.Clone(audiencePlatforms), OS: slices.Clone(audienceOS),
	}
}

// maxLevel 是最高登记级别。业务减少级别后，已有的更高级别的时长、商品按它对待（读、放置都按它），不改数据。
func (s *Service) maxLevel() int { return len(s.defs.list.Levels) }

// LevelTitle 是级别的名称；超过最高登记级别的按最高级别显示，0 返回空串。
func (s *Service) LevelTitle(level int) string {
	levels := s.defs.list.Levels
	if level <= 0 || len(levels) == 0 {
		return ""
	}
	return levels[min(level, len(levels))-1].Title
}

// requireLevel 检查后台保存的级别是已登记的级别。返回的文字给运营看。
func (s *Service) requireLevel(level int) error {
	if level < 1 || level > s.maxLevel() {
		return fmt.Errorf("会员级别要在 1 到 %d 之间，请重新选择", s.maxLevel())
	}
	return nil
}

// requireRules 检查引用的资格规则都已登记：引用了没登记的规则，资格永远判断不了。
func (s *Service) requireRules(rules []string) error {
	for _, r := range rules {
		if _, ok := s.defs.rules[r]; !ok {
			return fmt.Errorf("条件 %s 已停用（开发没有登记），请重新选择", r)
		}
	}
	return nil
}

// maxDuration 是授予、兑换码批次、免费试用和会员卡的时长上限：ParsePeriod 本身允许到 P1000Y，员工填错的代价太大。
const maxDuration = "P10Y"

// parseDuration 解析会员时长并检查上限；返回的文字给运营看。
func parseDuration(s string) (Period, error) {
	p, err := ParsePeriod(s)
	if err != nil {
		return Period{}, fmt.Errorf("时长要写成 P7D、P1M、P1Y 这样的格式")
	}
	anchor := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	limit, _ := ParsePeriod(maxDuration)
	if p.AddTo(anchor, 1, time.UTC).After(limit.AddTo(anchor, 1, time.UTC)) {
		return Period{}, fmt.Errorf("时长不能超过 10 年")
	}
	return p, nil
}
