package httpserver

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"app.local/internal/kit/authn"
	"app.local/internal/platform/apispec"
)

// 前台操作的访问前提分两类（docs/agents/auth.md 的"给操作加鉴权"）：
//   - 身份（必须登录、登录可选）：handler 要知道是谁才能干活，由读身份的入口（UserSessionFrom、OptionalUserSessionFrom）
//     强制，spec 的 security 是给客户端的文档；
//   - 门槛（最近验证、会员）：handler 不需要也能运行，没有天然的强制点，所以只由 spec 声明（写法见
//     apispec.ParseAPIOperations），由前台 server 在注册路由时统一装上检查，模块代码里没有门槛。

// Membership 回答用户现在是不是会员。平台只认识这个契约，不知道会员从哪来、怎么买、分几级；由提供会员的模块实现，组合根
// 交给 Deps.Membership。
type Membership interface {
	IsMember(ctx context.Context, userID string) (bool, error)
}

// accessRouter 包装 Echo 的默认 router：注册路由时按"请求方法 + 路由模板"查访问声明，有门槛就把 handler 换成"先检查
// 门槛、再调原 handler"。门槛检查因此在操作级中间件（限流、只接受 JSON、mw.Auth）之后、handler（含请求体绑定）之前，
// 不靠模块挂载。
//
// 查不到声明时不从 Add 返回错误：生成的注册代码走 echo.Group.Add，它在 Router.Add 返回错误时直接 panic，启动会崩溃而
// 不是由 New 返回带说明的错误。所以只记下问题，New 在全部注册完之后统一检查（check）。
type accessRouter struct {
	echo.Router
	ops        map[string]apispec.Access
	membership Membership

	unknown []string
	members []string // 注册了的、带会员门槛的操作
}

func newAccessRouter(ops []apispec.APIOperation, membership Membership) *accessRouter {
	m := make(map[string]apispec.Access, len(ops))
	for _, o := range ops {
		m[o.Method+" "+o.Route] = o.Access
	}
	// 与 echo.New() 的默认 router 配置一致。
	return &accessRouter{Router: echo.NewRouter(echo.RouterConfig{AllowOverwritingRoute: true}), ops: m, membership: membership}
}

func (r *accessRouter) Add(rt echo.Route) (echo.RouteInfo, error) {
	// 只看业务路由：/healthz、/docs 等不在 APIPrefix 下；分组带中间件时 Echo 自动注册的兜底路由没有 handler。
	if rt.Handler == nil || rt.Method == echo.RouteNotFound || !strings.HasPrefix(rt.Path, APIPrefix+"/") {
		return r.Router.Add(rt)
	}
	key := rt.Method + " " + rt.Path
	a, ok := r.ops[key]
	switch {
	case !ok:
		r.unknown = append(r.unknown, key)
	case a.Gated():
		if a.Member {
			r.members = append(r.members, key)
		}
		rt.Handler = r.gate(a, rt.Handler)
	}
	return r.Router.Add(rt)
}

// check 在全部路由注册完之后调用：只看本 server 注册了的路由。模块测试、拆出去的服务只注册一部分操作，"spec 的每个操作
// 都有人注册"是单体组合是否完整的问题，由 internal/app 的测试检查。
func (r *accessRouter) check() error {
	if len(r.unknown) > 0 {
		return fmt.Errorf("routes %s are not in api/openapi.yaml (Deps.Operations): 业务路由先写进 spec，组合根把解析结果"+
			"（apispec.ParseAPIOperations）交给 Deps.Operations", strings.Join(r.unknown, ", "))
	}
	if len(r.members) > 0 && r.membership == nil {
		return fmt.Errorf("routes %s declare member but no module provides membership (Deps.Membership)",
			strings.Join(r.members, ", "))
	}
	return nil
}

// gate 依次检查：身份（mw.Auth 已经识别过时命中本次请求的缓存，漏挂时在这里拒绝匿名）→ 会员 → 最近验证。先会员后
// 最近验证：两者都声明时，没开通会员的用户先看到"开通会员"，而不是先被要求重新验证、验证完才发现用不了。
func (r *accessRouter) gate(a apispec.Access, next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		s, err := UserSessionFrom(c)
		if err != nil {
			return err
		}
		if a.Member {
			ok, err := r.membership.IsMember(c.Request().Context(), s.UserID)
			if err != nil {
				return fmt.Errorf("httpserver: membership: %w", err)
			}
			if !ok {
				return authn.ErrMembershipRequired
			}
		}
		if a.RecentAuth && (s.ReauthUntil.IsZero() || !time.Now().Before(s.ReauthUntil)) {
			return authn.ErrReauthRequired
		}
		return next(c)
	}
}
