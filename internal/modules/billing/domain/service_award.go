package domain

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"app.local/internal/kit/errs"
	"app.local/internal/kit/page"
	"app.local/internal/kit/uow"
	"app.local/internal/modules/billing/events"
)

// errEligibilityInTransaction 是在事务里调用了资格规则，是 billing 自己的编程错误。
var errEligibilityInTransaction = errors.New("billing: eligibility rules must be checked before the transaction")

// eligible 依次判断资格规则，全部通过才算有资格。规则已不再登记时（组合根删掉了）按没有资格处理并记日志。
//
// 规则是业务回调，可能读别的模块（经组合根适配器），所以不能在事务里调用：别的模块的 Repository 会经 ctx 加入 billing 的
// 事务，拆成独立服务后就没有这个保证了。调用方在开事务之前判断，事务里只重新判断 billing 自己的事实。
func (s *Service) eligible(ctx context.Context, rules []string, q EligibilityQuery) (bool, error) {
	if len(rules) > 0 && uow.InTransaction(ctx) {
		return false, errEligibilityInTransaction
	}
	for _, name := range rules {
		rule, ok := s.defs.rules[name]
		if !ok {
			s.log().WarnContext(ctx, "billing: eligibility rule is referenced but not registered", slog.String("rule", name))
			return false, nil
		}
		ok, err := rule(ctx, q)
		if err != nil {
			return false, fmt.Errorf("billing: eligibility rule %s: %w", name, err)
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

// AwardInput 是员工发放、业务发放的参数。
type AwardInput struct {
	UserID   string
	Level    int
	Duration string
	// Source 只能是 admin、compensation（员工）或 business（业务发放）；试用和兑换码有自己的入口。
	Source  AwardSource
	StaffID string
	Reason  string
	// IdempotencyKey 在同一员工内唯一；业务发放是 GrantID。
	IdempotencyKey string
}

// GrantAward 是员工给用户发放一段会员（后台）：直接给“级别 + 时长”，不经支付，按放置规则排队，不拒绝。补偿送时长还是
// 送优惠码、送多少，是业务的决定；这里只负责发放并留下记录。
func (s *Service) GrantAward(ctx context.Context, in AwardInput) (*Award, error) {
	if in.Source != AwardAdmin && in.Source != AwardCompensation {
		return nil, ErrAwardSourceInvalid
	}
	return s.grant(ctx, in)
}

// grant 按 in 发放：级别已登记、时长合法，用户必须存在且没有注销；幂等键已用过且内容相同时返回已有的授予。
func (s *Service) grant(ctx context.Context, in AwardInput) (*Award, error) {
	in.Reason, in.Duration = strings.TrimSpace(in.Reason), strings.TrimSpace(in.Duration)
	if in.IdempotencyKey != "" {
		a, ok, err := s.replayAward(ctx, in)
		if ok || err != nil {
			return a, err
		}
	}
	if err := s.requireLevel(in.Level); err != nil {
		return nil, invalidAward(err.Error())
	}
	if _, err := parseDuration(in.Duration); err != nil {
		return nil, invalidAward(err.Error())
	}
	live, err := s.users.LiveUsers(ctx, []string{in.UserID})
	if err != nil {
		return nil, err
	}
	if !live[in.UserID] {
		return nil, ErrUserNotFound
	}
	a := &Award{
		ID: newID(), UserID: in.UserID, Source: in.Source, Level: in.Level, Duration: in.Duration,
		StaffID: in.StaffID, Reason: in.Reason, IdempotencyKey: in.IdempotencyKey,
	}
	err = s.uow.Run(ctx, func(ctx context.Context) error {
		if err := s.memberships.LockUser(ctx, a.UserID); err != nil {
			return err
		}
		return s.award(ctx, a, s.now())
	})
	if errors.Is(err, ErrAwardKeyTaken) {
		if existing, ok, replayErr := s.replayAward(ctx, in); ok || replayErr != nil {
			return existing, replayErr
		}
	}
	if err != nil {
		return nil, err
	}
	return a, nil
}

// invalidAward 是授予的级别或时长不合法；文字给运营看。
func invalidAward(msg string) error {
	return errs.New(errs.KindInvalid, awardInvalidCode, msg)
}

const awardInvalidCode = "billing_award_invalid"

// HandleGrantRequested 处理业务模块请求的发放（入站事件），按 GrantID 幂等（比较用户、级别、时长）。事件本身不合法、
// 级别没登记、时长不合法、用户不存在或已注销、同一个 GrantID 内容变了时记错误日志后丢弃（重试也不会变好）；其它错误交给
// 队列重试。
func (s *Service) HandleGrantRequested(ctx context.Context, e events.GrantRequested) error {
	grantID, okID := normalizeUUID(e.GrantID)
	userID, okUser := normalizeUUID(e.UserID)
	drop := func(why string) error {
		s.log().ErrorContext(ctx, "billing: dropped grant request", slog.String("reason", why),
			slog.String("grant_id", e.GrantID), slog.Int("membership_level", e.Level), slog.String("duration", e.Duration))
		return nil
	}
	if !okID || !okUser {
		return drop("invalid event")
	}
	_, err := s.grant(ctx, AwardInput{UserID: userID, Level: e.Level, Duration: e.Duration, Source: AwardBusiness,
		Reason: e.Reason, IdempotencyKey: grantID})
	if e, ok := errs.As(err); ok && e.Code == awardInvalidCode {
		return drop(e.Message)
	}
	switch {
	case errors.Is(err, ErrUserNotFound):
		return drop("user not found or deleted")
	case errors.Is(err, ErrIdempotencyKeyReused):
		return drop("grant id reused with different content")
	}
	return err
}

// replayAward 是幂等键已用过时的已有授予：用户、级别、时长、来源相同才算同一次（员工发放还比较原因）。
func (s *Service) replayAward(ctx context.Context, in AwardInput) (*Award, bool, error) {
	a, err := s.awards.AwardByKey(ctx, in.StaffID, in.IdempotencyKey)
	if errors.Is(err, ErrAwardNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if a.UserID != in.UserID || a.Level != in.Level || a.Duration != in.Duration || a.Source != in.Source ||
		in.Source != AwardBusiness && a.Reason != in.Reason {
		return nil, false, ErrIdempotencyKeyReused
	}
	return a, true, nil
}

// award 记下授予并放进时间线，必须在事务里、LockUser 之后调用。
func (s *Service) award(ctx context.Context, a *Award, now time.Time) error {
	if err := s.awards.CreateAward(ctx, a); err != nil {
		return err
	}
	return s.addTerm(ctx, &Term{
		UserID: a.UserID, Level: a.Level, SourceType: SourceAward, SourceID: a.ID, Duration: a.Duration, Count: 1,
	}, now, cause{Cause: awardCause(a.Source), CauseID: a.ID, Reason: events.ReasonAward})
}

func awardCause(src AwardSource) ChangeCause {
	switch src {
	case AwardTrial:
		return CauseTrial
	case AwardRedeem:
		return CauseRedeem
	}
	return CauseAward
}

// RevokeAward 收回一次授予（后台）：生效中的截到现在，排队的删除，后面的时长接上。已经收回过的什么也不做；时长已经用完的
// 拒绝（ErrAwardUsedUp）：收回不再改变会员，员工不需要做这个操作。
func (s *Service) RevokeAward(ctx context.Context, id, staffID, reason string) error {
	return s.inAwardUserLock(ctx, id, func(ctx context.Context) error {
		a, err := s.lockUnrevokedAward(ctx, id)
		if err != nil || a == nil {
			return err
		}
		now := s.now()
		used, err := s.awardUsedUp(ctx, a.ID, now)
		if err != nil {
			return err
		}
		if used {
			return ErrAwardUsedUp
		}
		return s.revokeLockedAward(ctx, a, now, staffID, reason, cause{Cause: CauseAwardRevoke, CauseID: id, Reason: events.ReasonRevoked})
	})
}

// inAwardUserLock 在一个事务里先锁授予所属的用户再执行 fn。
func (s *Service) inAwardUserLock(ctx context.Context, id string, fn func(ctx context.Context) error) error {
	a, err := s.awards.GetAward(ctx, id)
	if err != nil {
		return err
	}
	return s.uow.Run(ctx, func(ctx context.Context) error {
		if err := s.memberships.LockUser(ctx, a.UserID); err != nil {
			return err
		}
		return fn(ctx)
	})
}

// lockUnrevokedAward 在用户锁里加锁读出授予；已经收回过的返回 nil。
func (s *Service) lockUnrevokedAward(ctx context.Context, id string) (*Award, error) {
	a, err := s.awards.LockAward(ctx, id)
	if err != nil || a.RevokedAt != nil {
		return nil, err
	}
	return a, nil
}

// voidAward 是兑换码作废时收回它的授予：码作废了，授予不论用没用完都记为收回（时长用完的由 revokeTerm 跳过），
// 已经收回过的什么也不做。调用方已经 LockUser。
func (s *Service) voidAward(ctx context.Context, id, staffID, reason string, c cause) error {
	a, err := s.lockUnrevokedAward(ctx, id)
	if err != nil || a == nil {
		return err
	}
	return s.revokeLockedAward(ctx, a, s.now(), staffID, reason, c)
}

// revokeLockedAward 记下授予的收回并收回它的时长，a 已经在用户锁里加锁读出、还没收回。
func (s *Service) revokeLockedAward(ctx context.Context, a *Award, now time.Time, staffID, reason string, c cause) error {
	if err := s.awards.RevokeAward(ctx, a.ID, now, staffID, strings.TrimSpace(reason)); err != nil {
		return err
	}
	return s.revokeTerm(ctx, SourceAward, a.ID, now, c)
}

// awardUsedUp 是这次授予的时长已经用完。
func (s *Service) awardUsedUp(ctx context.Context, id string, now time.Time) (bool, error) {
	t, err := s.memberships.TermBySource(ctx, SourceAward, id)
	if err != nil {
		return false, err
	}
	segs, err := s.memberships.SegmentsBySource(ctx, SourceAward, id)
	if err != nil {
		return false, err
	}
	return usedUp(t, segs, now, s.cfg.Location)
}

// AwardRecord 是后台看到的一次授予；UsedUp 表示没收回、时长已经用完（到期），不能再收回。
type AwardRecord struct {
	*Award
	UsedUp bool
}

// Awards 是用户的授予记录（后台），页码分页。是否用完由用户的时长和时段推导，一页只读一次。
func (s *Service) Awards(ctx context.Context, userID string, p page.Request) (page.Result[AwardRecord], error) {
	r, err := s.awards.PageAwardsByUser(ctx, userID, p)
	if err != nil {
		return page.Result[AwardRecord]{}, err
	}
	out := page.Result[AwardRecord]{Items: make([]AwardRecord, 0, len(r.Items)), Total: r.Total, TotalCapped: r.TotalCapped}
	if len(r.Items) == 0 {
		return out, nil
	}
	terms, err := s.memberships.TermsByUser(ctx, userID)
	if err != nil {
		return page.Result[AwardRecord]{}, err
	}
	segs, err := s.memberships.Segments(ctx, userID)
	if err != nil {
		return page.Result[AwardRecord]{}, err
	}
	byAward := map[string]*Term{}
	for _, t := range terms {
		if t.SourceType == SourceAward {
			byAward[t.SourceID] = t
		}
	}
	byTerm := map[string][]*Segment{}
	for _, seg := range segs {
		byTerm[seg.TermID] = append(byTerm[seg.TermID], seg)
	}
	now := s.now()
	for _, a := range r.Items {
		rec := AwardRecord{Award: a}
		if t := byAward[a.ID]; t != nil {
			if rec.UsedUp, err = usedUp(t, byTerm[t.ID], now, s.cfg.Location); err != nil {
				return page.Result[AwardRecord]{}, err
			}
		}
		out.Items = append(out.Items, rec)
	}
	return out, nil
}
