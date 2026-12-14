package domain

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"uuid"

	"app.local/internal/kit/logctx"
)

// errLoginStale 是登录依赖的"身份还不存在"或"策略准备的账号"在事务提交前过期了：并发的首次登录先建了号（后到的在
// 唯一约束上失败），或准备策略之后登录方式换了账号。Login 整体重跑一次。
var errLoginStale = errors.New("login: identity changed concurrently")

// resolveLogin 是"解析账号"的登录分支，所有登录入口都只能经过它（经 Login）。created 报告账号是不是这次新建的。
func (s *Service) resolveLogin(ctx context.Context, ext ExternalIdentity, lc LoginClient) (*User, *Identity, bool, error) {
	idn, err := s.identities.GetByProviderSubject(ctx, ext.Provider, ext.Subject)
	if err != nil && !errors.Is(err, ErrIdentityNotFound) {
		return nil, nil, false, fmt.Errorf("resolve login: %w", err)
	}
	if idn != nil {
		// 状态以 TouchLogin 的条件 UPDATE 为准：先读后判断的话，和停用、注销并发时会给非 active 账号建会话。
		user, err := s.users.TouchLogin(ctx, idn.UserID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil, false, fmt.Errorf("resolve login: %w", ErrAccountUnavailable)
		}
		if err != nil {
			return nil, nil, false, fmt.Errorf("resolve login: %w", err)
		}
		if err := s.identities.TouchLogin(ctx, idn.ID, profileOf(ext)); err != nil {
			return nil, nil, false, fmt.Errorf("resolve login: %w", err)
		}
		if err := s.upsertOpenID(ctx, user.ID, ext); err != nil {
			return nil, nil, false, fmt.Errorf("resolve login: %w", err)
		}
		return user, idn, false, nil
	}

	source, _ := s.signupSources.resolve(lc.SignupSource)
	now := time.Now()
	user := &User{
		ID:           uuid.NewV7().String(),
		DisplayName:  normalizeDisplayName(ext.Name),
		AvatarUrl:    normalizeAvatarURL(ext.AvatarURL),
		Status:       UserStatusActive,
		LastLoginAt:  now,
		SignupClient: lc.Client,
		SignupSource: source,
	}
	if err := s.users.Create(ctx, user); err != nil {
		return nil, nil, false, fmt.Errorf("resolve login: create user: %w", err)
	}
	idn = &Identity{
		ID:          uuid.NewV7().String(),
		UserID:      user.ID,
		Provider:    ext.Provider,
		Subject:     ext.Subject,
		Profile:     profileOf(ext),
		LastLoginAt: &now,
	}
	if err := s.identities.Create(ctx, idn); err != nil {
		if errors.Is(err, ErrAlreadyBound) {
			// 并发的首次登录先提交了同一个身份：事务已经失效，由 Login 重跑，第二次走已有账号的分支。
			return nil, nil, false, errLoginStale
		}
		return nil, nil, false, fmt.Errorf("resolve login: create identity: %w", err)
	}
	if err := s.upsertOpenID(ctx, user.ID, ext); err != nil {
		return nil, nil, false, fmt.Errorf("resolve login: %w", err)
	}
	return user, idn, true, nil
}

// Login 在同一个事务里解析账号和建会话。登记了会话策略时，事务前先准备策略，事务里按策略顶掉旧会话（admitSession）。
// 同一身份并发首次登录时只建一个账号，两次登录都成功、恰好一次 AccountCreated 为 true：依赖的快照过期时（errLoginStale）
// 整体重跑一次，包括策略的准备；一次性凭证在调用 Login 之前已经校验过，重跑不需要客户端参与。重跑仍然过期时返回
// ErrLoginFailed。
func (s *Service) Login(ctx context.Context, lc LoginClient, ext ExternalIdentity) (*IssuedSession, error) {
	if err := CheckSignupSource(lc.SignupSource); err != nil {
		return nil, fmt.Errorf("login: %w", err)
	}
	issued, err := s.login(ctx, lc, ext)
	if errors.Is(err, errLoginStale) {
		issued, err = s.login(ctx, lc, ext)
	}
	if errors.Is(err, errLoginStale) {
		s.log().WarnContext(ctx, "user: login identity kept changing concurrently, giving up", slog.String("provider", ext.Provider))
		return nil, fmt.Errorf("login: %w", ErrLoginFailed)
	}
	return issued, err
}

func (s *Service) login(ctx context.Context, lc LoginClient, ext ExternalIdentity) (*IssuedSession, error) {
	prep, err := s.prepareSessionPolicy(ctx, lc, ext)
	if err != nil {
		return nil, err
	}
	var sess *Session
	var token string
	var created bool
	err = s.uow.Run(ctx, func(ctx context.Context) error {
		user, idn, isNew, err := s.resolveLogin(ctx, ext, lc)
		if err != nil {
			return err
		}
		if err := s.admitSession(ctx, prep, user.ID, isNew, lc); err != nil {
			return err
		}
		created = isNew
		sess, token, err = s.newSession(ctx, user.ID, &idn.ID, lc, ext.method())
		return err
	})
	if err != nil {
		return nil, err
	}
	if _, known := s.signupSources.resolve(lc.SignupSource); created && !known {
		// 来源是统计数据，不认得的值不让登录失败；靠这条日志发现客户端拼错或用了已删除模块的来源。
		s.log().WarnContext(logctx.WithUserID(ctx, sess.UserID), "user: unregistered signup source, recorded as direct",
			slog.String("signup_source", lc.SignupSource))
	}
	return &IssuedSession{Token: token, Session: *sess, AccountCreated: created}, nil
}

// preparedPolicy 是事务前准备好的会话策略。userID 为空表示准备时账号还不存在（首次登录）。
type preparedPolicy struct {
	enabled bool
	userID  string
	decide  Decide
}

// prepareSessionPolicy 在事务之前按登录方式预查账号并调用策略的 Prepare：策略可能要读其它模块，跨模块读不能放进
// 事务（见 docs/agents/modules.md）。账号还不存在时没有旧会话，不需要准备。
func (s *Service) prepareSessionPolicy(ctx context.Context, lc LoginClient, ext ExternalIdentity) (preparedPolicy, error) {
	if s.policy == nil {
		return preparedPolicy{}, nil
	}
	idn, err := s.identities.GetByProviderSubject(ctx, ext.Provider, ext.Subject)
	if errors.Is(err, ErrIdentityNotFound) {
		return preparedPolicy{enabled: true}, nil
	}
	if err != nil {
		return preparedPolicy{}, fmt.Errorf("login: prepare session policy: %w", err)
	}
	decide, err := s.policy.Prepare(ctx, lc.candidate(idn.UserID))
	if err != nil {
		return preparedPolicy{}, fmt.Errorf("login: prepare session policy: %w", err)
	}
	return preparedPolicy{enabled: true, userID: idn.UserID, decide: decide}, nil
}

// admitSession 在登录事务里执行策略：resolveLogin 的 TouchLogin 已锁住用户行，同一账号的并发登录在这里排队，
// 列出的有效会话包含先提交的那次登录。
func (s *Service) admitSession(ctx context.Context, prep preparedPolicy, userID string, created bool, lc LoginClient) error {
	if !prep.enabled {
		return nil
	}
	if prep.userID != userID {
		if prep.userID == "" && created {
			return nil
		}
		// 准备之后、加锁之前登录方式换了账号（并发的首次登录先提交，或换绑）：准备的数据已经过期，由 Login 重跑。
		return errLoginStale
	}
	if prep.decide == nil {
		return nil
	}
	sessions, err := s.sessions.ListActiveByUser(ctx, userID)
	if err != nil {
		return fmt.Errorf("login: list active sessions: %w", err)
	}
	active := make([]ActiveSession, 0, len(sessions))
	known := make(map[string]bool, len(sessions))
	for _, v := range sessions {
		active = append(active, ActiveSession{
			ID: v.ID, Client: v.Client, DeviceClass: v.DeviceClass, DeviceName: v.DeviceName,
			CreatedAt: v.CreatedAt, LastUsedAt: v.LastUsedAt,
		})
		known[v.ID] = true
	}
	revoke, err := prep.decide(lc.candidate(userID), active)
	if err != nil {
		return fmt.Errorf("login: session policy: %w", err)
	}
	for _, id := range revoke {
		if !known[id] {
			return fmt.Errorf("login: session policy returned session %q that is not an active session of the user", id)
		}
	}
	if len(revoke) == 0 {
		return nil
	}
	if err := s.sessions.RevokeReplaced(ctx, userID, revoke); err != nil {
		return fmt.Errorf("login: revoke replaced sessions: %w", err)
	}
	return nil
}

func (lc LoginClient) candidate(userID string) SessionCandidate {
	return SessionCandidate{UserID: userID, Client: lc.Client, DeviceClass: lc.DeviceClass, DeviceName: lc.DeviceName}
}

// Reauthenticate 校验身份属于当前账号、验证方式够强（checkReauthStrength），成功后更新会话的 auth_time 和 amr。
// 第三方、验证码的重新验证都经过这里。
func (s *Service) Reauthenticate(ctx context.Context, sid string, ext ExternalIdentity) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
		sess, err := s.validSession(ctx, sid)
		if err != nil {
			return fmt.Errorf("reauthenticate: %w", err)
		}
		idn, err := s.identities.GetByProviderSubject(ctx, ext.Provider, ext.Subject)
		if errors.Is(err, ErrIdentityNotFound) {
			return fmt.Errorf("reauthenticate: %w", ErrReauthWrongAccount)
		}
		if err != nil {
			return fmt.Errorf("reauthenticate: %w", err)
		}
		if idn.UserID != sess.UserID {
			return fmt.Errorf("reauthenticate: %w", ErrReauthWrongAccount)
		}
		if err := s.checkReauthStrength(ctx, sess.UserID, ext); err != nil {
			return fmt.Errorf("reauthenticate: %w", err)
		}
		return s.sessions.UpdateAuthTime(ctx, sid, time.Now(), ext.method())
	})
}
