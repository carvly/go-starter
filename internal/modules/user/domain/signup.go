package domain

import (
	"fmt"
	"regexp"
	"strings"
)

// SignupSourceDirect 是 starter 内置的注册来源：没有声明来源，或声明的值没有登记时写入它。
const SignupSourceDirect = "direct"

// SignupSourcePattern 是注册来源的格式，api/openapi.yaml 的 SignupSource 和 api/admin.yaml 的筛选参数写同一个 pattern。
const SignupSourcePattern = `^[a-z][a-z0-9_]{0,63}$`

var signupSourcePattern = regexp.MustCompile(SignupSourcePattern)

// ValidSignupSource 报告 v 是不是格式合法的注册来源。格式是固定的契约，不随登记变化。
func ValidSignupSource(v string) bool {
	return signupSourcePattern.MatchString(v)
}

// CheckSignupSource 校验客户端声明的注册来源，空串表示没有声明。登录入口在用掉一次性凭证（授权码、nonce、验证码）
// 和写 state 之前调用它，格式不合法的请求客户端修正后可以直接重试。
func CheckSignupSource(declared string) error {
	if declared != "" && !ValidSignupSource(declared) {
		return ErrSignupSourceInvalid
	}
	return nil
}

// SignupSources 是登记的注册来源，在组合根装配时登记，之后只读。
type SignupSources struct {
	names map[string]bool
}

// Add 登记 module 声明的来源；名字格式不合法、不以 module 加下划线开头、重复或是保留的 direct 时 panic。
func (r *SignupSources) Add(module string, names ...string) {
	if r.names == nil {
		r.names = map[string]bool{}
	}
	for _, v := range names {
		if v == SignupSourceDirect {
			panic(fmt.Sprintf("user: signup source %q is reserved", v))
		}
		if !ValidSignupSource(v) {
			panic(fmt.Sprintf("user: signup source %q must match %s", v, SignupSourcePattern))
		}
		if !strings.HasPrefix(v, module+"_") || len(v) == len(module)+1 {
			panic(fmt.Sprintf("user: signup source %q must start with %q", v, module+"_"))
		}
		if r.names[v] {
			panic(fmt.Sprintf("user: signup source %q registered twice", v))
		}
		r.names[v] = true
	}
}

// resolve 返回建号时写入的来源：登记过的和内置的 direct 原样写入，没有声明或没有登记的写 direct；known 为 false 表示
// 声明了服务端不认得的值。
func (r *SignupSources) resolve(declared string) (source string, known bool) {
	if declared == "" || declared == SignupSourceDirect {
		return SignupSourceDirect, true
	}
	if r != nil && r.names[declared] {
		return declared, true
	}
	return SignupSourceDirect, false
}
