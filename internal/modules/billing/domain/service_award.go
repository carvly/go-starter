package domain

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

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

// AwardInput 是员工发放的参数。
type AwardInput struct {
	UserID    string
	ProductID string
	// Quantity 为 0 时按 1。
	Quantity int64
	// Source 只能是 admin 或 compensation；试用和兑换码有自己的入口。
	Source  AwardSource
	StaffID string
	Reason  string
	// IdempotencyKey 在同一员工内唯一；空串只用于试用、兑换等非员工操作。
	IdempotencyKey string
}

// GrantAward 是员工给用户发放一份商品的权益（后台）：不经支付，派生的权益与买了这件商品相同，带时长的接在同级时长之后。
// 补偿送时长还是送优惠码、送多少，是业务的决定；这里只负责发放并留下记录。
func (s *Service) GrantAward(ctx context.Context, in AwardInput) (*Award, error) {
	if in.Quantity == 0 {
		in.Quantity = 1
	}
	if in.Source != AwardAdmin && in.Source != AwardCompensation {
		return nil, ErrAwardSourceInvalid
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.IdempotencyKey != "" {
		a, ok, err := s.replayAward(ctx, in)
		if ok || err != nil {
			return a, err
		}
	}
	p, err := s.catalog.GetProduct(ctx, in.ProductID)
	if err != nil {
		return nil, err
	}
	return s.grant(ctx, in, p)
}

// grant 按 in 发放商品 p：草稿不能发（权益声明还会改），用户必须存在且没有注销；幂等键冲突时返回已有的授予。
func (s *Service) grant(ctx context.Context, in AwardInput, p *Product) (*Award, error) {
	if p.Status == ProductDraft {
		return nil, ErrAwardProductInvalid
	}
	if in.Quantity < 1 || in.Quantity > maxQuantity || p.Kind == ProductNonConsumable && in.Quantity != 1 {
		return nil, ErrQuantityInvalid
	}
	live, err := s.users.LiveUsers(ctx, []string{in.UserID})
	if err != nil {
		return nil, err
	}
	if !live[in.UserID] {
		return nil, ErrUserNotFound
	}
	a := &Award{
		ID: newID(), UserID: in.UserID, Source: in.Source, ProductID: p.ID, Quantity: in.Quantity,
		StaffID: in.StaffID, Reason: in.Reason, IdempotencyKey: in.IdempotencyKey,
	}
	if err := s.uow.Run(ctx, func(ctx context.Context) error { return s.award(ctx, a, p) }); err != nil {
		if errors.Is(err, ErrAwardKeyTaken) {
			if existing, ok, replayErr := s.replayAward(ctx, in); ok || replayErr != nil {
				return existing, replayErr
			}
		}
		return nil, err
	}
	return a, nil
}

// HandleGrantRequested 处理业务模块请求的发放（入站事件），按 GrantID 幂等。事件本身不合法、商品不存在或是草稿、
// 用户不存在或已注销、同一个 GrantID 内容变了时记错误日志后丢弃（重试也不会变好）；其它错误交给队列重试。
func (s *Service) HandleGrantRequested(ctx context.Context, e events.GrantRequested) error {
	grantID, okID := normalizeUUID(e.GrantID)
	userID, okUser := normalizeUUID(e.UserID)
	drop := func(why string) error {
		s.log().ErrorContext(ctx, "billing: dropped grant request", slog.String("reason", why),
			slog.String("grant_id", e.GrantID), slog.String("product_code", e.ProductCode), slog.Int64("quantity", e.Quantity))
		return nil
	}
	if !okID || !okUser || e.ProductCode == "" || e.Quantity < 0 {
		return drop("invalid event")
	}
	if e.Quantity == 0 {
		e.Quantity = 1
	}
	p, err := s.catalog.ProductByCode(ctx, e.ProductCode)
	if errors.Is(err, ErrProductNotFound) {
		return drop("product not found")
	}
	if err != nil {
		return err
	}
	in := AwardInput{UserID: userID, ProductID: p.ID, Quantity: e.Quantity, Source: AwardBusiness,
		Reason: strings.TrimSpace(e.Reason), IdempotencyKey: grantID}
	if _, ok, err := s.replayAward(ctx, in); ok || err != nil {
		if errors.Is(err, ErrIdempotencyKeyReused) {
			return drop("grant id reused with different content")
		}
		return err
	}
	_, err = s.grant(ctx, in, p)
	switch {
	case errors.Is(err, ErrAwardProductInvalid):
		return drop("product is a draft")
	case errors.Is(err, ErrQuantityInvalid):
		return drop("invalid quantity")
	case errors.Is(err, ErrUserNotFound):
		return drop("user not found or deleted")
	case errors.Is(err, ErrIdempotencyKeyReused):
		return drop("grant id reused with different content")
	}
	return err
}

func (s *Service) replayAward(ctx context.Context, in AwardInput) (*Award, bool, error) {
	a, err := s.awards.AwardByKey(ctx, in.StaffID, in.IdempotencyKey)
	if errors.Is(err, ErrAwardNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if a.UserID != in.UserID || a.ProductID != in.ProductID || a.Quantity != in.Quantity || a.Source != in.Source || a.Reason != in.Reason {
		return nil, false, ErrIdempotencyKeyReused
	}
	return a, true, nil
}

// award 记下授予并发放，必须在事务里调用。
func (s *Service) award(ctx context.Context, a *Award, p *Product) error {
	if err := s.awards.CreateAward(ctx, a); err != nil {
		return err
	}
	return s.fulfill(ctx, a.source(), p)
}

// RevokeAward 收回一次授予（后台）：时段截到现在，还没开始的删除，周期额度停发，发出的额度作废剩余，后面还没开始的时长
// 前移补上。用掉的额度不追扣。已经收回过的什么也不做。
func (s *Service) RevokeAward(ctx context.Context, id, staffID, reason string) error {
	return s.uow.Run(ctx, func(ctx context.Context) error { return s.revokeAwardByID(ctx, id, staffID, reason) })
}

// revokeAward 收回已加锁、还没收回的授予。
func (s *Service) revokeAward(ctx context.Context, a *Award, staffID, reason string) error {
	return s.revokeAwardWithCause(ctx, a, staffID, reason, "award_revoke", a.ID)
}

func (s *Service) revokeAwardWithCause(ctx context.Context, a *Award, staffID, reason, causeType, causeID string) error {
	p, err := s.catalog.GetProduct(ctx, a.ProductID)
	if err != nil {
		return err
	}
	if err := s.awards.RevokeAward(ctx, a.ID, s.now(), staffID, reason); err != nil {
		return err
	}
	return s.reclaimSource(ctx, a.source(), p, Reclaim{RevokesAccess: true}, events.ReasonRevoked, causeType, causeID)
}

// Awards 是用户的授予记录（后台），页码分页。
func (s *Service) Awards(ctx context.Context, userID string, p page.Request) (page.Result[*Award], error) {
	return s.awards.PageAwardsByUser(ctx, userID, p)
}
