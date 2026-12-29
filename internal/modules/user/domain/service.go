package domain

import (
	"log/slog"

	"app.local/internal/kit/uow"
)

type Service struct {
	users      Repository
	identities IdentityRepository
	openIDs    WeChatOpenIDRepository
	sessions   SessionRepository
	states     OAuthStateRepository
	codes      VerificationCodeRepository
	counters   VerificationCounterRepository
	publisher  Publisher
	uow        uow.UnitOfWork
	logger     *slog.Logger
	cfg        Config
	policy     SessionPolicy
	// guards 是注销前置检查，启动时登记完，之后只读。
	guards []DeletionGuard
	// otp 为 nil 时验证码不可用（没有登记 EnableOTP）；启动时登记完，之后只读。
	otp *OTP
	// files 为 nil 时上传头像不可用（没有登记 SetAvatarFiles）；启动时登记完，之后只读。
	files AvatarFiles
	// signupSources 是业务模块登记的注册来源；启动时登记完，之后只读。
	signupSources SignupSources
	// defaultDisplayName 生成建号时的默认昵称，默认是 SuffixedDisplayName("用户")；defaultDisplayNameSet 报告组合根
	// 是否已用 SetDefaultDisplayName 替换过。启动时登记完，之后只读。
	defaultDisplayName    func() string
	defaultDisplayNameSet bool
}

// AddSignupSources 登记 module 声明的注册来源，只在启动时调用；规则见 SignupSources.Add。
func (s *Service) AddSignupSources(module string, names ...string) {
	s.signupSources.Add(module, names...)
}

// SetAvatarFiles 登记上传头像用到的文件能力，只在启动时调用。
func (s *Service) SetAvatarFiles(f AvatarFiles) { s.files = f }

func NewService(d Deps) *Service {
	return &Service{
		users:      d.Users,
		identities: d.Identities,
		openIDs:    d.OpenIDs,
		sessions:   d.Sessions,
		states:     d.States,
		codes:      d.Codes,
		counters:   d.Counters,
		publisher:  d.Publisher,
		uow:        d.UoW,
		logger:     d.Logger,
		cfg:        d.Config,
		policy:     d.SessionPolicy,

		defaultDisplayName: SuffixedDisplayName("用户"),
	}
}

// SetSessionPolicy 在启动时登记会话策略。只能有一个：已经有策略（配置启用了内置策略，或重复登记）时 panic，
// 多个策略的先后没有自然定义，需要组合的在一个实现里组合。
func (s *Service) SetSessionPolicy(p SessionPolicy) {
	if p == nil {
		panic("user: SetSessionPolicy: policy is nil")
	}
	if s.policy != nil {
		panic("user: SetSessionPolicy: a session policy is already set (USER_SESSION_SLOT_LIMIT or an earlier SetSessionPolicy)")
	}
	s.policy = p
}

func (s *Service) log() *slog.Logger {
	if s.logger != nil {
		return s.logger
	}
	return slog.Default()
}

const (
	DefaultListLimit = 20
	MaxListLimit     = 100
)

func normalizeLimit(limit int) int {
	if limit <= 0 || limit > MaxListLimit {
		return DefaultListLimit
	}
	return limit
}
