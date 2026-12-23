package app

import (
	"github.com/labstack/echo/v5"

	"app.local/internal/modules/billing"
	"app.local/internal/modules/file"
	"app.local/internal/modules/staff"
	"app.local/internal/modules/user"
	"app.local/internal/platform/cli"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/queue"
)

// 新增或删除一个模块改组合根的 modules.go（本文件）、migrate.go、module_configs.go 三个文件（跨模块调用另加
// adapters_*.go、业务能力清单另加 capabilities_*.go，文件名里带模块名，删除工具按名字找到它们）。约定：每个模块只占 import 一行、Modules 字段一行、buildModules 里构造一行（变量名
// 固定为 <模块>M，构造参数里引用了谁就依赖谁）、返回值一行、注册切片里各一行。tools/starter 的删除执行器
// （modules_go.go）按这个约定逐行删除，internal/app 的测试检查每个模块目录都在这里注册过。
//
// 构造行推导不出的依赖写在可选的 moduleRequires 里，例如 order 的事件只有 fulfillment 消费，删掉
// fulfillment 时 order 也要删：var moduleRequires = map[string][]string{"order": {"fulfillment"}}

type Modules struct {
	Billing *billing.Module
	File    *file.Module
	Staff   *staff.Module
	User    *user.Module
}

func buildModules(in *Infra, configs moduleConfigs) *Modules {
	staffM := staff.New(staff.Deps{DB: in.DBTx, Config: configs.Staff, Argon2: in.Config.Argon2, Operations: adminOperations(), Logger: in.Logger, AdminOrigin: in.Config.HTTP.AdminOrigin})
	userM := user.New(user.Deps{DB: in.DBTx, Config: configs.User, Queue: in.Queue, Redis: in.Redis, Logger: in.Logger, AssertionVerifier: in.AssertionVerifier, Metrics: in.Metrics, HTTPClientMetrics: in.HTTPClientMetrics, PublicBaseURL: in.Config.HTTP.PublicBaseURL, SessionCookie: httpserver.SessionCookieFrom(in.Config.HTTP)})
	billingM := billing.New(billing.Deps{DB: in.DBTx, Config: configs.Billing, Queue: in.Queue, Logger: in.Logger, Metrics: in.Metrics, Auth: userM.Middleware(), Users: billingUsers{userM.Service}, Channels: billing.ChannelDeps{WeChatOpenIDs: billingUsers{userM.Service}, WeChatMini: billingWeChatMini(configs.User.WeChat.Mini, in.HTTPClientMetrics), HTTPClientMetrics: in.HTTPClientMetrics}, Redis: in.Redis})
	fileM := file.New(file.Deps{DB: in.DBTx, Config: configs.File, Queue: in.Queue, Logger: in.Logger, Auth: userM.Middleware(), Owners: fileUsers{userM.Service}, Redis: in.Redis, PageOrigins: filePageOrigins(in), Metrics: in.Metrics, HTTPClientMetrics: in.HTTPClientMetrics})
	registerBillingCapabilities(billingM, userM.Service)
	userM.AddDataCleaner(billingM.UserDataCleaner())
	userM.AddDeletionGuard(userBilling{billingM.Service})
	fileM.AddPurposes("user", fileUserPurposes(userM)...)
	userM.SetFiles(userFiles{fileM.Service})
	userM.AddDataCleaner(fileM.UserDataCleaner())
	return &Modules{
		Billing: billingM,
		File:    fileM,
		Staff:   staffM,
		User:    userM,
	}
}

func (m *Modules) httpRegistrars() []func(*echo.Group) {
	return []func(*echo.Group){
		m.Billing.RegisterHTTP,
		m.File.RegisterHTTP,
		m.User.RegisterHTTP,
	}
}

// internalRegistrars 是在 api 内部端口上有接口的模块（RegisterInternalHTTP，挂在 /internal 下）：网关等基础设施
// 调用的接口，不面向客户端、不进 spec。
func (m *Modules) internalRegistrars() []func(*echo.Group) {
	return []func(*echo.Group){
		m.User.RegisterInternalHTTP,
	}
}

// adminRegistrars 是有后台操作的模块（RegisterAdminHTTP，挂在 /admin/v1 下）。
func (m *Modules) adminRegistrars() []func(*echo.Group) {
	return []func(*echo.Group){
		m.Billing.RegisterAdminHTTP,
		m.File.RegisterAdminHTTP,
		m.Staff.RegisterAdminHTTP,
		m.User.RegisterAdminHTTP,
	}
}

// adminContentSources 是后台页面要直接访问的外部来源（加进后台的 CSP），由需要的模块提供。
func (m *Modules) adminContentSources() []func() httpserver.ContentSources {
	return []func() httpserver.ContentSources{
		m.File.AdminContentSources,
	}
}

// adminAuth 是后台的会话与权限检查，由提供员工账号的模块实现。为空时，只要有后台路由，
// 后台 server 就拒绝启动；删除演练删掉提供它的模块时，后台接入面整体去掉。
func (m *Modules) adminAuth() []echo.MiddlewareFunc {
	return []echo.MiddlewareFunc{
		m.Staff.AdminGuard(),
	}
}

// userIdentity 是前台用户的身份识别，由提供前台登录的模块实现。为空时所有前台请求都是匿名（必须登录的操作随提供方
// 一起被删除演练去掉）；多于一个时前台 server 拒绝启动。
func (m *Modules) userIdentity() []httpserver.UserIdentifier {
	return []httpserver.UserIdentifier{
		m.User.Identifier(),
	}
}

// membership 回答是不是会员，由提供会员的模块实现。前台 server 注册了 spec 里声明 member 的操作时必须恰好一个，否则
// 拒绝启动；没有这样的操作时可以为空。
func (m *Modules) membership() []httpserver.Membership {
	return []httpserver.Membership{
		m.Billing.Membership(),
	}
}

func (m *Modules) jobRegistrars() []func(*queue.Workers) {
	return []func(*queue.Workers){
		m.Billing.RegisterJobs,
		m.File.RegisterJobs,
		m.Staff.RegisterJobs,
		m.User.RegisterJobs,
	}
}

func (m *Modules) commandRegistrars() []func() []cli.Command {
	return []func() []cli.Command{
		m.Staff.Commands,
	}
}

func (m *Modules) periodicJobRegistrars() []func() []queue.Periodic {
	return []func() []queue.Periodic{
		m.Billing.PeriodicJobs,
		m.File.PeriodicJobs,
		m.Staff.PeriodicJobs,
		m.User.PeriodicJobs,
	}
}

// 持有用户数据的模块在全部模块构造完成后登记清理器，每个登记独占一行：
// userM.AddDataCleaner(memberM.UserDataCleaner())。
// 登记行不产生构造依赖；模块经公开资料查询做每日清扫时才真实依赖 user。
