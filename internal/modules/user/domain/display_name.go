package domain

import (
	"fmt"
	"math/rand/v2"
)

// SuffixedDisplayName 返回一个默认昵称生成函数：前缀加"·"和 4 位十六进制大写随机串，如"用户·3F2A"。随机串只用来让
// 没改过昵称的人互相分得开，不保证唯一（约 6.5 万种），昵称本来就允许重名。
func SuffixedDisplayName(prefix string) func() string {
	return func() string {
		return fmt.Sprintf("%s·%04X", prefix, rand.N(0x10000))
	}
}

// SetDefaultDisplayName 在启动时替换建号时的默认昵称生成函数（登录方式没有给昵称时调用，如手机号、小程序入口）。
// 只能登记一次：nil 或重复登记时 panic。
func (s *Service) SetDefaultDisplayName(gen func() string) {
	if gen == nil {
		panic("user: SetDefaultDisplayName: generator is nil")
	}
	if s.defaultDisplayNameSet {
		panic("user: SetDefaultDisplayName: already set")
	}
	s.defaultDisplayName, s.defaultDisplayNameSet = gen, true
}

// signupDisplayName 是建号时的昵称：第三方给的昵称规范化后非空就用它，否则用默认昵称；登记的生成函数返回空白时
// 退回内置的默认昵称，users.display_name 不会是空串。
func (s *Service) signupDisplayName(external string) string {
	if v := normalizeDisplayName(external); v != "" {
		return v
	}
	if v := normalizeDisplayName(s.defaultDisplayName()); v != "" {
		return v
	}
	return SuffixedDisplayName("用户")()
}
