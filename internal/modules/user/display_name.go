package user

import "app.local/internal/modules/user/domain"

// SuffixedDisplayName 返回"前缀·4 位随机串"的默认昵称生成函数，供 SetDefaultDisplayName 使用。
func SuffixedDisplayName(prefix string) func() string { return domain.SuffixedDisplayName(prefix) }

// SetDefaultDisplayName 在组合根完成模块构造后替换建号时的默认昵称（登录方式没有给昵称时使用），用独立一行登记、
// 不带条件，如 userM.SetDefaultDisplayName(user.SuffixedDisplayName("某某用户"))。不登记时是"用户·3F2A"这样的
// 默认昵称；只能登记一次，nil 或重复登记时 panic。
func (m *Module) SetDefaultDisplayName(gen func() string) {
	m.Service.SetDefaultDisplayName(gen)
}
