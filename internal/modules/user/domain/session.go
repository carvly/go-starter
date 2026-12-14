package domain

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"time"
	"uuid"

	"app.local/internal/kit/secrand"
)

// Authenticate 是每个请求的会话校验（会话识别器和网关校验端点共用）：按令牌摘要查会话（带 users.status），已吊销、
// 已过期、空闲超时、账号非 active 返回 ErrInvalidToken，被新登录顶掉的返回 ErrSessionReplaced（都是 401）；查询失败
// 原样返回，渲染成 500：同样拒绝，但客户端不会因为服务端故障清掉令牌。会话有效时按需更新 last_used_at（touch）。
func (s *Service) Authenticate(ctx context.Context, token string) (*Session, error) {
	if !wellFormedToken(token) {
		return nil, fmt.Errorf("authenticate: %w", ErrInvalidToken)
	}
	hash := secrand.Hash(token)
	sess, err := s.sessions.GetValidByTokenHash(ctx, hash)
	if err == nil {
		s.touch(ctx, sess)
		return sess, nil
	}
	if !errors.Is(err, ErrSessionNotFound) {
		return nil, fmt.Errorf("authenticate: %w", err)
	}
	// 能按摘要查到行的人本身就持有令牌，告诉他"被顶掉了"不泄露别人的信息。
	raw, err := s.sessions.GetByTokenHash(ctx, hash)
	if err != nil && !errors.Is(err, ErrSessionNotFound) {
		return nil, fmt.Errorf("authenticate: %w", err)
	}
	if raw != nil && raw.Replaced {
		return nil, fmt.Errorf("authenticate: %w", ErrSessionReplaced)
	}
	return nil, fmt.Errorf("authenticate: %w", ErrInvalidToken)
}

// touchInterval 是 last_used_at 的更新间隔：距上次更新不到它时不写库，空闲判断因此最多有这么大的误差。
const touchInterval = time.Minute

// touch 节流更新 last_used_at：大多数请求只有一条查询。失败只记 Warn、不拒绝请求：它只影响空闲判断的精度。
func (s *Service) touch(ctx context.Context, sess *Session) {
	if time.Since(sess.LastUsedAt) <= touchInterval {
		return
	}
	if err := s.sessions.Touch(ctx, sess.ID, touchInterval); err != nil {
		s.log().WarnContext(ctx, "user: touch session failed", slog.String("sid", sess.ID), slog.Any("error", err))
	}
}

// tokenBytes 是会话令牌的随机字节数；令牌是它的无填充 base64url 编码（secrand.URL），长度 tokenLength。
const tokenBytes = 32

var tokenLength = base64.RawURLEncoding.EncodedLen(tokenBytes)

// wellFormedToken 报告令牌的长度和字符集是否符合 newSession 的输出；不符合的不查库。
func wellFormedToken(token string) bool {
	if len(token) != tokenLength {
		return false
	}
	for _, c := range []byte(token) {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

// validSession 是已登录操作（绑定、重新验证）取当前会话：失效时返回 ErrInvalidToken，查询失败原样返回（500），
// 和 Authenticate 一样不把服务端故障说成登录失效。
func (s *Service) validSession(ctx context.Context, sid string) (*Session, error) {
	sess, err := s.sessions.GetValid(ctx, sid)
	if errors.Is(err, ErrSessionNotFound) {
		return nil, ErrInvalidToken
	}
	return sess, err
}

// newSession 建一行会话，返回会话令牌（明文只出现在登录响应里，库里只存它的摘要）。
func (s *Service) newSession(ctx context.Context, userID string, loginIdentityID *string, lc LoginClient, method string) (*Session, string, error) {
	token := secrand.URL(tokenBytes)
	now := time.Now()
	sess := &Session{
		ID:              uuid.NewV7().String(),
		UserID:          userID,
		Client:          lc.Client,
		ClientVersion:   lc.ClientVersion,
		ClientOS:        lc.ClientOS,
		DeviceClass:     lc.DeviceClass,
		AMR:             []string{method},
		LoginIdentityID: loginIdentityID,
		AuthTime:        now,
		TokenHash:       secrand.Hash(token),
		DeviceName:      lc.DeviceName,
		IP:              lc.IP,
		UserAgent:       lc.UserAgent,
		CreatedAt:       now,
		UpdatedAt:       now,
		LastUsedAt:      now,
		ExpiresAt:       now.Add(s.cfg.SessionMaxAge),
	}
	if err := s.sessions.Create(ctx, sess); err != nil {
		return nil, "", fmt.Errorf("new session: %w", err)
	}
	return sess, token, nil
}

// Logout 登出：按令牌摘要吊销会话。幂等：令牌缺失、格式不对、查不到或会话已失效都不报错。
func (s *Service) Logout(ctx context.Context, token string) error {
	if !wellFormedToken(token) {
		return nil
	}
	sess, err := s.sessions.GetByTokenHash(ctx, secrand.Hash(token))
	if errors.Is(err, ErrSessionNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("logout: %w", err)
	}
	if err := s.sessions.Revoke(ctx, sess.ID); err != nil {
		return fmt.Errorf("logout: %w", err)
	}
	return nil
}

// ListMySessions 分页列出当前账号的有效会话（设备列表）：已吊销、过期和空闲超时的都不列。
func (s *Service) ListMySessions(ctx context.Context, userID, cursor string, limit int) ([]*Session, string, error) {
	v, next, err := s.sessions.PageByUser(ctx, userID, cursor, normalizeLimit(limit))
	if err != nil {
		return nil, "", fmt.Errorf("list my sessions: %w", err)
	}
	return v, next, nil
}

// RevokeMySession 是当前账号踢下线自己的一个会话。
func (s *Service) RevokeMySession(ctx context.Context, userID, sid string) error {
	return s.KickSession(ctx, userID, sid)
}

func (s *Service) ListSessions(ctx context.Context, userID string) ([]*Session, error) {
	v, err := s.sessions.ListByUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	return v, nil
}

// KickSession 只吊销属于该用户的会话，不暴露他人会话的存在。
func (s *Service) KickSession(ctx context.Context, userID, sid string) error {
	sess, err := s.sessions.Get(ctx, sid)
	if err != nil {
		return fmt.Errorf("kick session: %w", err)
	}
	if sess.UserID != userID {
		return fmt.Errorf("kick session: %w", ErrSessionNotFound)
	}
	if err := s.sessions.Revoke(ctx, sid); err != nil {
		return fmt.Errorf("kick session: %w", err)
	}
	return nil
}

// revokedSessionRetention 是已吊销会话行的物理删除保留期：保留期内鉴权还能查到被顶掉的会话、返回
// session_replaced（列表只列有效会话），超过后由 user_cleanup 删除。
const revokedSessionRetention = 7 * 24 * time.Hour

// PurgeExpired 删除 oauth_states、verification_codes、verification_counters 的过期行，user_sessions 的过期行和
// 吊销超过 revokedSessionRetention 的行。由 user_cleanup 定时任务调用。
func (s *Service) PurgeExpired(ctx context.Context) (PurgeResult, error) {
	now := time.Now()
	var r PurgeResult
	var err error
	if r.OAuthStates, err = s.states.PurgeExpired(ctx, now); err != nil {
		return r, fmt.Errorf("purge expired: %w", err)
	}
	if r.Sessions, err = s.sessions.PurgeExpired(ctx, now, revokedSessionRetention); err != nil {
		return r, fmt.Errorf("purge expired: %w", err)
	}
	if r.VerificationCodes, err = s.codes.PurgeExpired(ctx, now); err != nil {
		return r, fmt.Errorf("purge expired: %w", err)
	}
	if r.VerificationCounters, err = s.counters.PurgeExpired(ctx, now); err != nil {
		return r, fmt.Errorf("purge expired: %w", err)
	}
	return r, nil
}
