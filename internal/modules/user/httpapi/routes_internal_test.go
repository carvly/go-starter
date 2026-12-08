package httpapi

import (
	"os"
	"reflect"
	"testing"

	"github.com/labstack/echo/v5"
	"go.yaml.in/yaml/v4"
)

func rateLimitMarker(next echo.HandlerFunc) echo.HandlerFunc { return next }
func otherMarker(next echo.HandlerFunc) echo.HandlerFunc     { return next }

// 挂了按 IP 限流的操作会返回 429，spec 必须声明，客户端才能从契约和生成类型里知道要按 retry_after 等待。
func TestRateLimitedOperationsDeclare429(t *testing.T) {
	raw, err := os.ReadFile("../../../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	responses, err := operationResponses(raw)
	if err != nil {
		t.Fatal(err)
	}
	rl := reflect.ValueOf(rateLimitMarker).Pointer()
	mws := operationMiddlewares(Middlewares{Auth: otherMarker, RequireRecentAuth: otherMarker, RateLimit: rateLimitMarker})
	checked := 0
	for id, chain := range mws {
		for _, m := range chain {
			if reflect.ValueOf(m).Pointer() != rl {
				continue
			}
			checked++
			r, ok := responses[id]
			if !ok {
				t.Errorf("%s 不在 api/openapi.yaml 里", id)
			} else if _, ok := r["429"]; !ok {
				t.Errorf("%s 挂了 RateLimit，但 api/openapi.yaml 没有声明 429：补 $ref: \"#/components/responses/TooManyRequests\"", id)
			}
		}
	}
	if checked == 0 {
		t.Fatal("没有找到挂了 RateLimit 的操作：标记方式失效，检查会永远通过")
	}
}

// operationResponses 按 operationId 取每个操作声明的响应。path item 里除了 HTTP 方法还有 parameters、summary 等键，只解码方法。
func operationResponses(raw []byte) (map[string]map[string]any, error) {
	var spec struct {
		Paths map[string]map[string]yaml.Node `yaml:"paths"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		return nil, err
	}
	responses := map[string]map[string]any{}
	for _, item := range spec.Paths {
		for method, node := range item {
			switch method {
			case "get", "put", "post", "delete", "options", "head", "patch", "trace":
			default:
				continue
			}
			var op struct {
				OperationID string         `yaml:"operationId"`
				Responses   map[string]any `yaml:"responses"`
			}
			if err := node.Decode(&op); err != nil {
				return nil, err
			}
			if op.OperationID != "" {
				responses[op.OperationID] = op.Responses
			}
		}
	}
	return responses, nil
}

// 生成器建的资源在 path 级别声明 parameters（列表），不能当成操作解码。
func TestOperationResponses_SkipsPathLevelKeys(t *testing.T) {
	raw := []byte(`
paths:
  /widgets/{id}:
    parameters:
      - $ref: "#/components/parameters/ID"
    summary: 一个部件
    get:
      operationId: getWidget
      responses:
        "200": { description: ok }
        "429": { description: too many }
`)
	got, err := operationResponses(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["getWidget"]["429"]; !ok || len(got) != 1 {
		t.Errorf("operationResponses = %v", got)
	}
}
