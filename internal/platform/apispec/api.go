package apispec

import (
	"fmt"
	"slices"
)

// 前台操作的门槛写在 security requirement 的角色名里（OpenAPI 3.1 起非 oauth2 方案也可以写角色），由前台 server 执行
// （httpserver 的 access.go）：
//
//	security: [{bearerAuth: [recent_auth]}]   # 最近验证过身份（† 操作）
//	security: [{bearerAuth: [member]}]        # 是会员（不分级别）
const (
	RoleRecentAuth = "recent_auth"
	RoleMember     = "member"
)

// Access 是一个前台操作声明的门槛；零值是没有门槛。
type Access struct {
	// RecentAuth：要求最近验证过身份（UserSession.ReauthUntil 未过）。
	RecentAuth bool
	// Member：要求现在是会员（不分级别）。
	Member bool
}

// Gated 报告操作是否声明了门槛。
func (a Access) Gated() bool { return a.RecentAuth || a.Member }

// APIOperation 是 api/openapi.yaml 里的一个前台操作。
type APIOperation struct {
	Method string
	// Route 是 Echo 的路由模板，带 APIPrefix，如 /v1/billing/orders/:id。
	Route  string
	Tag    string
	Access Access
}

// ParseAPIOperations 从 openapi.yaml 得到"请求方法 + 路由模板 → 门槛"。门槛按生效的 security 取（没写的操作继承根级）；
// 写法不合规则时返回错误，前台 server 拿不到声明就启动不了：
//   - 角色名只能是 recent_auth、member；
//   - 带角色时 security 只能有这一项：不能和 {}（登录可选）并存，也不能有第二种方式（多项是"或"）；
//   - 根级 security 不能带角色：否则所有没写 security 的操作都悄悄继承门槛，声明不再在操作上可见。
func ParseAPIOperations(spec []byte) ([]APIOperation, error) {
	doc, err := parse(spec, APIPrefix)
	if err != nil {
		return nil, fmt.Errorf("parse api spec: %w", err)
	}
	if hasRoles(doc.Security) {
		return nil, fmt.Errorf("parse api spec: 根级 security 不能带角色（%v）：门槛写在需要它的操作上", doc.Security)
	}
	ops := make([]APIOperation, 0, len(doc.Ops))
	for _, o := range doc.Ops {
		security, err := EffectiveSecurity(doc.Security, o.node)
		if err != nil {
			return nil, fmt.Errorf("parse api spec: %s %s: %w", o.Method, o.Route, err)
		}
		access, err := accessOf(security)
		if err != nil {
			return nil, fmt.Errorf("parse api spec: %s %s: %w", o.Method, o.Route, err)
		}
		ops = append(ops, APIOperation{Method: o.Method, Route: o.Route, Tag: o.Tag, Access: access})
	}
	return ops, nil
}

func hasRoles(s SecurityRequirements) bool {
	return slices.ContainsFunc(s, func(req map[string][]string) bool {
		for _, roles := range req {
			if len(roles) > 0 {
				return true
			}
		}
		return false
	})
}

func accessOf(s SecurityRequirements) (Access, error) {
	if !hasRoles(s) {
		return Access{}, nil
	}
	if len(s) != 1 {
		return Access{}, fmt.Errorf("security %v：带角色时只能有这一项（不能和 {} 或其它鉴权方式并存）", s)
	}
	if len(s[0]) != 1 {
		return Access{}, fmt.Errorf("security %v：带角色的一项只能有一个鉴权方案", s)
	}
	var a Access
	for scheme, roles := range s[0] {
		for _, role := range roles {
			switch role {
			case RoleRecentAuth:
				a.RecentAuth = true
			case RoleMember:
				a.Member = true
			default:
				return Access{}, fmt.Errorf("%s 的角色 %q 不认识：只能是 %s、%s（会员不分级别）", scheme, role, RoleRecentAuth, RoleMember)
			}
		}
	}
	return a, nil
}
