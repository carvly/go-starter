package api

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// 场景指南写在 tag 描述里，Redoc v3 渲染：## 标题进左侧导航，锚点是 #/<tag>/<标题原文>；操作页是
// #/<tag>/<operationId 小写>。子 tag（带 parent）的路由带父 tag 前缀：#/<parent>/<tag>/...。写法见 docs/agents/http.md
// 的"场景指南"。
func TestScenarios(t *testing.T) {
	for name, spec := range map[string][]byte{"openapi.yaml": OpenAPISpec, "admin.yaml": AdminSpec} {
		problems, err := scenarioProblems(spec)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, p := range problems {
			t.Errorf("%s: %s（写法见 docs/agents/http.md 的\"场景指南\"）", name, p)
		}
	}
}

// 子 tag 的路由带父 tag 前缀；## 标题按每个 tag 各自唯一，父子同名不冲突。
func TestScenarioProblems_SubTagRoutes(t *testing.T) {
	spec := "openapi: 3.2.0\n" +
		"tags:\n" +
		"  - name: catalog\n    description: |\n" +
		"      ## 写评价\n\n" +
		"      ## catalog-reviews\n\n" +
		"      见 [评价](#/catalog/catalog-reviews)、[写](#/catalog/catalog-reviews/写评价)、[操作](#/catalog/catalog-reviews/createReview)。\n" +
		"      错的：[缺前缀](#/catalog-reviews/写评价)、[挂错 tag](#/catalog/createreview)、[缺前缀的页](#/catalog-reviews)。\n" +
		"  - name: catalog-reviews\n    parent: catalog\n    description: |\n" +
		"      ## 写评价\n\n" +
		"      回到 [商品目录](#/catalog/写评价)。\n" +
		"paths:\n" +
		"  /reviews:\n    post:\n      operationId: createReview\n      tags: [catalog-reviews]\n"
	problems, err := scenarioProblems([]byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"tag catalog: 场景标题 ## catalog-reviews 与子 tag catalog-reviews 的路由相同",
		"tag catalog: 链接 #/catalog-reviews/写评价 指向不存在的 tag、操作或场景",
		"tag catalog: 链接 #/catalog/createreview 指向不存在的 tag、操作或场景，它在子 tag catalog-reviews 下：#/catalog/catalog-reviews/createreview",
		"tag catalog: 链接 #/catalog-reviews 指向不存在的 tag、操作或场景",
	}
	if !slices.Equal(problems, want) {
		t.Fatalf("problems =\n%s\nwant\n%s", strings.Join(problems, "\n"), strings.Join(want, "\n"))
	}
}

func TestScenarioProblems_ReportsEachMistake(t *testing.T) {
	spec := "openapi: 3.2.0\n" +
		"info:\n  description: |\n    见 [缺失](#/nope)、[带 title](#/user \"t\")。\n" +
		"tags:\n" +
		"  - name: user\n    description: |\n" +
		"      ## 登录\n\n" +
		"      ```mermaid\n      sequenceDiagram\n          A->>B: x\n      ```\n\n" +
		"      只有图，没有步骤。\n\n" +
		"      ## 登录\n\n" +
		"      ## 有 空格\n\n" +
		"      ## nativelogin\n\n" +
		"      ## NativeLogin\n\n" +
		"       ## 缩进的标题\n\n" +
		"      ~~~mermaid\n      sequenceDiagram\n          A->>B: x\n      ```\n      ~~~\n\n" +
		"      ### 小节\n\n" +
		"      见 [不存在的场景](#/user/%E4%B8%8D%E5%AD%98%E5%9C%A8)、[别的 tag 的操作](#/user/listorders)。\n" +
		"  - name: billing\n    description: |\n" +
		"      见 [登录](#/user/登录)、[操作](#/user/nativeLogin)、[订单](#/billing/listorders)。\n" +
		"  - name: orders\n    description: |\n" +
		"      ```mermaid\n      sequenceDiagram\n          A->>B: x\n      ```\n" +
		"paths:\n" +
		"  /login:\n    post:\n      operationId: nativeLogin\n      tags: [user]\n" +
		"  /orders:\n    get:\n      operationId: listOrders\n      tags: [billing]\n      description: 回到 [场景](#/user/登录)。\n"
	problems, err := scenarioProblems([]byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(problems, "\n")
	for _, want := range []string{
		"info.description: 链接 #/nope 指向不存在的 tag、操作或场景",
		`info.description: 链接 #/user "t" 不能带 title`,
		"tag user: 场景标题 ## 登录 重复",
		"tag user: 场景标题 ## 有 空格 只能含中文、字母、数字和连字符",
		"tag user: 场景标题 ## nativelogin 与操作 nativeLogin 的锚点相同",
		"tag user: 场景标题 ## NativeLogin 重复",
		"tag user: 场景标题 ## NativeLogin 与操作 nativeLogin 的锚点相同",
		"tag user: 场景 缩进的标题 的 mermaid 图之后缺少编号列表（文字步骤）",
		"tag orders: 场景 （第一个 ## 之前） 的 mermaid 图之后缺少编号列表（文字步骤）",
		"tag user: 不能用 ### 及更深的标题：### 小节",
		"tag user: 场景 登录 的 mermaid 图之后缺少编号列表（文字步骤）",
		"tag user: 链接 #/user/不存在 指向不存在的 tag、操作或场景",
		"tag user: 链接 #/user/listorders 指向不存在的 tag、操作或场景",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("没有报出 %q，实际：\n%s", want, got)
		}
	}
	if strings.Contains(got, "tag billing") || strings.Contains(got, "listOrders") {
		t.Errorf("合法的链接被误报：\n%s", got)
	}
}

type scenarioSpec struct {
	Info struct {
		Description string `yaml:"description"`
	} `yaml:"info"`
	Tags []struct {
		Name        string `yaml:"name"`
		Parent      string `yaml:"parent"`
		Description string `yaml:"description"`
	} `yaml:"tags"`
	Paths map[string]map[string]any `yaml:"paths"`
}

var (
	markdownLinkRe    = regexp.MustCompile(`\[[^\[\]]*\]\(([^)]*)\)`)
	headingRe         = regexp.MustCompile(`^ {0,3}(#{2,})[ \t]+(.*?)[ \t]*$`)
	scenarioTitleRe   = regexp.MustCompile(`^[\p{Han}A-Za-z0-9-]+$`)
	numberedListRe    = regexp.MustCompile(`^\s*\d+\.\s`)
	scenarioMethodSet = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace", "query"}
)

func scenarioProblems(data []byte) ([]string, error) {
	var spec scenarioSpec
	if err := yaml.Unmarshal(data, &spec); err != nil {
		return nil, err
	}
	type operation struct{ id, description, key string }
	tagOps := map[string][]operation{}
	var ops []operation
	for path, item := range spec.Paths {
		for method, raw := range item {
			op, ok := raw.(map[string]any)
			if !ok || !slices.Contains(scenarioMethodSet, method) {
				continue
			}
			id, _ := op["operationId"].(string)
			description, _ := op["description"].(string)
			o := operation{id: id, description: description, key: strings.ToUpper(method) + " " + path}
			ops = append(ops, o)
			tags, _ := op["tags"].([]any)
			for _, tag := range tags {
				if name, ok := tag.(string); ok {
					tagOps[name] = append(tagOps[name], o)
				}
			}
		}
	}
	slices.SortFunc(ops, func(a, b operation) int { return strings.Compare(a.key, b.key) })

	var problems []string
	// tag → 可链接的锚点：操作按小写 operationId（Redoc 规范化大小写），场景按 ## 标题原文。
	// 按 tag 的路由（子 tag 是 <parent>/<tag>）建表：链接只认 Redoc 实际的路由。
	opAnchors, titleAnchors := map[string]map[string]bool{}, map[string]map[string]bool{}
	route := map[string]string{}
	for _, tag := range spec.Tags {
		route[tag.Name] = tag.Name
		if tag.Parent != "" {
			route[tag.Name] = tag.Parent + "/" + tag.Name
		}
		r := route[tag.Name]
		opAnchors[r], titleAnchors[r] = map[string]bool{}, map[string]bool{}
		for _, op := range tagOps[tag.Name] {
			opAnchors[r][strings.ToLower(op.id)] = true
		}
	}
	for _, tag := range spec.Tags {
		where := "tag " + tag.Name
		titles := map[string]bool{} // 小写：Redoc 对锚点大小写不敏感
		scenario := "（第一个 ## 之前）"
		var fence codeFence
		mermaid, needSteps := false, false
		missingSteps := func() {
			if needSteps {
				problems = append(problems, fmt.Sprintf("%s: 场景 %s 的 mermaid 图之后缺少编号列表（文字步骤）", where, scenario))
			}
			needSteps = false
		}
		for line := range strings.SplitSeq(tag.Description, "\n") {
			trimmed := strings.TrimSpace(line)
			if fenceLine, opened, info := fence.step(line); fenceLine {
				if opened {
					mermaid = info == "mermaid"
				} else if mermaid {
					needSteps = true
				}
				continue
			}
			if fence.open() {
				continue
			}
			if numberedListRe.MatchString(line) {
				needSteps = false
			}
			m := headingRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			if len(m[1]) > 2 {
				problems = append(problems, fmt.Sprintf("%s: 不能用 ### 及更深的标题：%s", where, trimmed))
				continue
			}
			missingSteps()
			scenario = m[2]
			switch {
			case titles[strings.ToLower(scenario)]:
				problems = append(problems, fmt.Sprintf("%s: 场景标题 ## %s 重复", where, scenario))
			case !scenarioTitleRe.MatchString(scenario):
				problems = append(problems, fmt.Sprintf("%s: 场景标题 ## %s 只能含中文、字母、数字和连字符", where, scenario))
			}
			for _, child := range spec.Tags {
				if child.Parent == tag.Name && strings.EqualFold(child.Name, scenario) {
					problems = append(problems, fmt.Sprintf("%s: 场景标题 ## %s 与子 tag %s 的路由相同", where, scenario, child.Name))
				}
			}
			for _, op := range tagOps[tag.Name] {
				if strings.EqualFold(op.id, scenario) {
					problems = append(problems, fmt.Sprintf("%s: 场景标题 ## %s 与操作 %s 的锚点相同", where, scenario, op.id))
				}
			}
			titles[strings.ToLower(scenario)] = true
			titleAnchors[route[tag.Name]][scenario] = true
		}
		missingSteps()
	}

	checkLinks := func(where, text string) {
		var links [][]string
		for line := range strings.SplitSeq(stripFences(text), "\n") {
			links = append(links, markdownLinkRe.FindAllStringSubmatch(line, -1)...)
		}
		for _, m := range links {
			target := m[1]
			if !strings.HasPrefix(target, "#/") {
				continue
			}
			if strings.ContainsAny(target, " \t") {
				problems = append(problems, fmt.Sprintf("%s: 链接 %s 不能带 title", where, target))
				continue
			}
			decoded, err := url.PathUnescape(strings.TrimPrefix(target, "#/"))
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: 链接 %s 不是合法的 URL 编码", where, target))
				continue
			}
			tag, rest, _ := strings.Cut(decoded, "/")
			if child, childRest, _ := strings.Cut(rest, "/"); opAnchors[tag+"/"+child] != nil {
				tag, rest = tag+"/"+child, childRest
			}
			ops, ok := opAnchors[tag]
			if !ok || (rest != "" && !titleAnchors[tag][rest] && !ops[strings.ToLower(rest)]) {
				problem := fmt.Sprintf("%s: 链接 #/%s 指向不存在的 tag、操作或场景", where, decoded)
				// 操作或场景挪进子 tag 后旧地址失效：找得到时直接给出新地址。
				for _, child := range spec.Tags {
					r := route[child.Name]
					if child.Parent == tag && rest != "" && (titleAnchors[r][rest] || opAnchors[r][strings.ToLower(rest)]) {
						problem += fmt.Sprintf("，它在子 tag %s 下：#/%s/%s", child.Name, r, rest)
					}
				}
				problems = append(problems, problem)
			}
		}
	}
	checkLinks("info.description", spec.Info.Description)
	for _, tag := range spec.Tags {
		checkLinks("tag "+tag.Name, tag.Description)
	}
	for _, op := range ops {
		checkLinks(op.key, op.description)
	}
	return problems, nil
}

// stripFences 去掉代码块：mermaid 图源和示例代码里的方括号不是链接。规则与 tools/starter 删除模块时退化链接一致。
func stripFences(text string) string {
	var out []string
	var fence codeFence
	for line := range strings.SplitSeq(text, "\n") {
		if fenceLine, _, _ := fence.step(line); !fenceLine && !fence.open() {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// codeFence 跟踪 ``` 或 ~~~（三个及以上）围起来的代码块：用同一种字符、不少于开头长度、没有信息串的行关闭。
type codeFence struct{ marker string }

func (f *codeFence) open() bool { return f.marker != "" }

// step 处理一行：是围栏行时返回 true，opened 表示它打开了代码块，info 是打开时的信息串（如 mermaid）。
func (f *codeFence) step(line string) (fenceLine, opened bool, info string) {
	t := strings.TrimSpace(line)
	var marker string
	for _, c := range []string{"`", "~"} {
		if n := len(t) - len(strings.TrimLeft(t, c)); n >= 3 {
			marker = t[:n]
		}
	}
	switch {
	case marker == "":
		return false, false, ""
	case f.marker == "":
		f.marker = marker
		return true, true, strings.TrimSpace(t[len(marker):])
	case marker[0] == f.marker[0] && len(marker) >= len(f.marker) && t == marker:
		f.marker = ""
		return true, false, ""
	default:
		return false, false, ""
	}
}
