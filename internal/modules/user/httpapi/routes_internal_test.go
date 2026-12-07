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
	var spec struct {
		Paths map[string]map[string]struct {
			OperationID string         `yaml:"operationId"`
			Responses   map[string]any `yaml:"responses"`
		} `yaml:"paths"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	responses := map[string]map[string]any{}
	for _, ops := range spec.Paths {
		for _, op := range ops {
			if op.OperationID != "" {
				responses[op.OperationID] = op.Responses
			}
		}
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
