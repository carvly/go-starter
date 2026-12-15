package apispec

import "fmt"

// AdminOperation 是 api/admin.yaml 里的一个后台操作。
type AdminOperation struct {
	Method string
	// Route 是 Echo 的路由模板，带 AdminAPIPrefix，如 /admin/v1/accounts/:id，
	// 与中间件里 c.Path() 的值一致。
	Route      string
	Permission string
	Tag        string
	// Tag 是所属模块的根 tag（操作挂在子 tag 下时也是根 tag），Summary 是操作的 summary，
	// TagSummary 是根 tag 的 summary（模块的中文名），用于在角色权限页上按模块说明每个权限码管哪些操作。
	Summary    string
	TagSummary string
}

// ParseAdminOperations 从 admin.yaml 得到"请求方法 + 路由模板 → x-permission"。
func ParseAdminOperations(spec []byte) ([]AdminOperation, error) {
	doc, err := parse(spec, AdminAPIPrefix)
	if err != nil {
		return nil, fmt.Errorf("parse admin spec: %w", err)
	}
	ops := make([]AdminOperation, 0, len(doc.Ops))
	for _, o := range doc.Ops {
		var op struct {
			Permission string `yaml:"x-permission"`
		}
		if err := o.node.Decode(&op); err != nil {
			return nil, fmt.Errorf("parse admin spec: %s %s: %w", o.Method, o.Route, err)
		}
		ops = append(ops, AdminOperation{
			Method:     o.Method,
			Route:      o.Route,
			Permission: op.Permission,
			Tag:        o.Tag,
			Summary:    o.Summary,
			TagSummary: o.TagSummary,
		})
	}
	return ops, nil
}
