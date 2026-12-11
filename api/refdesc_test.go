package api

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// Redoc 对直接引用 schema 的字段（属性的 $ref、参数的 schema.$ref）只显示字段自己的 description，被引用 schema 的
// description 不再显示；共享 enum 的取值说明写在 schema 里，字段再写描述就把它盖住了。数组的 items 引用不受影响。
func TestRefDescriptionsNotShadowed(t *testing.T) {
	for name, spec := range map[string][]byte{"openapi.yaml": OpenAPISpec, "admin.yaml": AdminSpec} {
		problems, err := shadowedRefDescriptions(spec)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, p := range problems {
			t.Errorf("%s: %s（见 docs/agents/http.md 的 spec 写法）", name, p)
		}
	}
}

func TestShadowedRefDescriptions_ReportsEachMistake(t *testing.T) {
	spec := `openapi: 3.2.0
paths:
  /orders/{channel}:
    get:
      parameters:
        - name: channel
          in: path
          description: 渠道
          schema: { $ref: "#/components/schemas/Channel" }
        - name: channels
          in: query
          description: 多个渠道
          schema: { type: array, items: { $ref: "#/components/schemas/Channel" } }
        - name: bare
          in: query
          description: 没有描述的 schema
          schema: { $ref: "#/components/schemas/Bare" }
components:
  parameters:
    SharedChannel:
      name: channel
      in: path
      description: 渠道
      schema: { $ref: "#/components/schemas/Channel" }
  schemas:
    Channel:
      type: string
      enum: [a, b]
      description: 各取值的含义
    Bare:
      type: string
    Order:
      type: object
      properties:
        channel:
          $ref: "#/components/schemas/Channel"
          description: 下单的渠道
        titled: { title: 渠道, $ref: "#/components/schemas/Channel" }
        plain: { $ref: "#/components/schemas/Channel" }
`
	problems, err := shadowedRefDescriptions([]byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"components.parameters.SharedChannel 写了 description，会盖住 Channel 的描述",
		"components.schemas.Order.properties.channel 写了 description，会盖住 Channel 的描述",
		"paths./orders/{channel}.get.parameters[0] 写了 description，会盖住 Channel 的描述",
	}
	for i := range want {
		want[i] += shadowHint
	}
	if got := strings.Join(problems, "\n"); got != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
}

const shadowHint = "：去掉字段的 description，字段特有的说明写进被引用 schema 的描述或操作描述"

func shadowedRefDescriptions(data []byte) ([]string, error) {
	var spec map[string]any
	if err := yaml.Unmarshal(data, &spec); err != nil {
		return nil, err
	}
	components, _ := spec["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	described := func(node map[string]any) (string, bool) {
		ref, _ := node["$ref"].(string)
		name, ok := strings.CutPrefix(ref, "#/components/schemas/")
		if !ok {
			return "", false
		}
		target, _ := schemas[name].(map[string]any)
		desc, _ := target["description"].(string)
		return name, desc != ""
	}

	var problems []string
	var walk func(node any, path string)
	walk = func(node any, path string) {
		switch v := node.(type) {
		case map[string]any:
			if _, ok := v["description"]; ok {
				ref := v
				if _, isParam := v["in"]; isParam {
					ref, _ = v["schema"].(map[string]any)
				}
				if name, ok := described(ref); ok {
					problems = append(problems, fmt.Sprintf("%s 写了 description，会盖住 %s 的描述%s", path, name, shadowHint))
				}
			}
			for k, child := range v {
				walk(child, path+"."+k)
			}
		case []any:
			for i, child := range v {
				walk(child, fmt.Sprintf("%s[%d]", path, i))
			}
		}
	}
	for k, v := range spec {
		walk(v, k)
	}
	sort.Strings(problems)
	return problems, nil
}
