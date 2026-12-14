package user

// AddSignupSources 登记 module 声明的注册来源（获客渠道），由组合根在全部模块构造完成后调用，每个声明方独占一行：
// userM.AddSignupSources("invite", inviteM.SignupSources()...)。名字必须以模块名加下划线开头、格式为
// ^[a-z][a-z0-9_]{0,63}$；重复、格式不合法、缺少前缀或登记保留的 direct 时 panic。客户端声明了没有登记的值时，
// 新账号按 direct 记录，登录照常成功（见 internal/modules/user/docs/user.md 的"注册来源与新用户"）。
func (m *Module) AddSignupSources(module string, names ...string) {
	m.Service.AddSignupSources(module, names...)
}
