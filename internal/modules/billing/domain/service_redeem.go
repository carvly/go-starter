package domain

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"app.local/internal/kit/page"
)

// RedeemBatchInput 是新建一批兑换码的参数（后台）。
type RedeemBatchInput struct {
	Name      string
	Purpose   RedeemPurpose
	ProductID string
	// Quantity 为 0 时按 1。
	Quantity         int64
	CodeCount        int
	OncePerUser      bool
	StartsAt         *time.Time
	ExpiresAt        *time.Time
	SettlePriceCents int64
	SettleCurrency   string
	StaffID          string
	IdempotencyKey   string
}

type RedeemBatchFilter struct {
	Status []RedeemBatchStatus
	// ProductID 非空时只列兑换这个商品的批次。
	ProductID string
}

type RedeemBatchStats struct {
	Redeemed int
	Voided   int
	Unused   int
	Revoked  int
}

type RedeemBatchDetail struct {
	Batch *RedeemBatch
	Stats RedeemBatchStats
}

// CreateRedeemBatch 新建一批兑换码（后台），返回批次和全部码的明文。明文只在这里出现一次，由后台导出给员工，库里只存哈希。
func (s *Service) CreateRedeemBatch(ctx context.Context, in RedeemBatchInput) (*RedeemBatch, []string, error) {
	if in.Quantity == 0 {
		in.Quantity = 1
	}
	b := &RedeemBatch{
		ID: newID(), Name: strings.TrimSpace(in.Name), Purpose: in.Purpose, ProductID: in.ProductID, Quantity: in.Quantity,
		CodeCount: in.CodeCount, OncePerUser: in.OncePerUser, StartsAt: storedTime(in.StartsAt), ExpiresAt: storedTime(in.ExpiresAt),
		SettlePriceCents: in.SettlePriceCents, SettleCurrency: strings.ToUpper(strings.TrimSpace(in.SettleCurrency)),
		Status: RedeemBatchActive, CreatedBy: in.StaffID, IdempotencyKey: in.IdempotencyKey,
	}
	if b.IdempotencyKey != "" {
		existing, ok, err := s.replayRedeemBatch(ctx, b)
		if ok || err != nil {
			return existing, nil, err
		}
	}
	if err := b.validate(); err != nil {
		return nil, nil, err
	}
	p, err := s.catalog.GetProduct(ctx, b.ProductID)
	if err != nil {
		return nil, nil, err
	}
	if p.Status == ProductDraft {
		return nil, nil, ErrAwardProductInvalid
	}
	if b.Quantity < 1 || b.Quantity > maxQuantity || p.Kind == ProductNonConsumable && b.Quantity != 1 {
		return nil, nil, ErrQuantityInvalid
	}
	codes := make([]string, b.CodeCount)
	hashes := make([]string, b.CodeCount)
	for i := range codes {
		codes[i] = newRedeemCode()
		normalized, _ := normalizeRedeemCode(codes[i])
		hashes[i] = hashRedeemCode(normalized)
	}
	if err := s.uow.Run(ctx, func(ctx context.Context) error { return s.redeem.CreateRedeemBatch(ctx, b, hashes) }); err != nil {
		if errors.Is(err, ErrRedeemBatchKeyTaken) {
			if existing, ok, replayErr := s.replayRedeemBatch(ctx, b); ok || replayErr != nil {
				return existing, nil, replayErr
			}
		}
		return nil, nil, err
	}
	return b, codes, nil
}

func (s *Service) replayRedeemBatch(ctx context.Context, b *RedeemBatch) (*RedeemBatch, bool, error) {
	existing, err := s.redeem.RedeemBatchByKey(ctx, b.CreatedBy, b.IdempotencyKey)
	if errors.Is(err, ErrRedeemBatchNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if existing.Name != b.Name || existing.Purpose != b.Purpose || existing.ProductID != b.ProductID || existing.Quantity != b.Quantity ||
		existing.CodeCount != b.CodeCount || existing.OncePerUser != b.OncePerUser || !equalTime(existing.StartsAt, b.StartsAt) ||
		!equalTime(existing.ExpiresAt, b.ExpiresAt) || existing.SettlePriceCents != b.SettlePriceCents || existing.SettleCurrency != b.SettleCurrency {
		return nil, false, ErrIdempotencyKeyReused
	}
	return existing, true, nil
}

// storedTime 把请求里的时间截到库能存的微秒，重放时才能和库里读出的值比较。
func storedTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := t.Truncate(time.Microsecond)
	return &v
}

func (s *Service) GetRedeemBatch(ctx context.Context, id string) (*RedeemBatch, error) {
	return s.redeem.GetRedeemBatch(ctx, id)
}

func (s *Service) ListRedeemBatches(ctx context.Context, f RedeemBatchFilter, p page.Request) (page.Result[*RedeemBatchDetail], error) {
	if err := normalizeProductFilter(&f.ProductID); err != nil {
		return page.Result[*RedeemBatchDetail]{}, err
	}
	return s.redeem.ListRedeemBatches(ctx, f, p)
}

func (s *Service) RedeemBatchDetail(ctx context.Context, id string) (*RedeemBatchDetail, error) {
	return s.redeem.RedeemBatchDetail(ctx, id)
}

func (s *Service) LookupRedeemCode(ctx context.Context, code string) (*RedeemCode, error) {
	normalized, ok := normalizeRedeemCode(code)
	if !ok {
		return nil, ErrRedeemCodeInvalid
	}
	return s.redeem.GetRedeemCode(ctx, hashRedeemCode(normalized))
}

// Redeem 用兑换码兑换（前台），返回产生的授予。只在配置的端可用（RedeemPlatforms）。在一个事务里：校验批次状态和有效期、
// 把码从 unused 改为 redeemed（同一条 SQL 判断，并发兑换只有一个成功）、每人限一个的批次记下兑换过、写入授予并发放；
// 任何一步不满足整体回滚，码仍然可用。码不存在、已作废、已被别人兑换、批次不在有效期一律返回 ErrRedeemCodeInvalid；
// 只有被自己兑换过时返回 ErrRedeemCodeUsed。
func (s *Service) Redeem(ctx context.Context, userID, code string, client ClientContext) (*Award, error) {
	if !slices.Contains(s.cfg.RedeemPlatforms, client.Platform) {
		return nil, ErrRedeemUnavailable
	}
	normalized, ok := normalizeRedeemCode(code)
	if !ok {
		return nil, ErrRedeemCodeInvalid
	}
	hash := hashRedeemCode(normalized)
	var a *Award
	err := s.uow.Run(ctx, func(ctx context.Context) error {
		now := s.now()
		c, err := s.redeem.GetRedeemCode(ctx, hash)
		if err != nil {
			return err
		}
		if c.Status == RedeemCodeRedeemed && c.RedeemedBy == userID {
			return ErrRedeemCodeUsed
		}
		b, err := s.redeem.GetRedeemBatch(ctx, c.BatchID)
		if err != nil {
			return err
		}
		if c.Status != RedeemCodeUnused || !b.open(now) {
			return ErrRedeemCodeInvalid
		}
		// 上面只是读，真正的判断在这条条件更新里：并发兑换同一个码时只有一个成功，其余按无效处理。
		if _, err := s.redeem.ClaimRedeemCode(ctx, hash, userID, now); err != nil {
			return err
		}
		if b.OncePerUser {
			first, err := s.redeem.InsertRedeemClaim(ctx, b.ID, userID)
			if err != nil {
				return err
			}
			if !first {
				return ErrRedeemLimitReached
			}
		}
		p, err := s.catalog.GetProduct(ctx, b.ProductID)
		if err != nil {
			return err
		}
		a = &Award{ID: newID(), UserID: userID, Source: AwardRedeem, SourceRef: b.ID, ProductID: p.ID, Quantity: b.Quantity}
		if err := s.award(ctx, a, p); err != nil {
			return err
		}
		return s.redeem.SetRedeemCodeAward(ctx, hash, a.ID)
	})
	if err != nil {
		return nil, err
	}
	return a, nil
}

// VoidRedeemBatch 作废一批兑换码（后台）：没兑换的码立即失效；revoke 为 true 时已兑换的码产生的授予一并收回。
func (s *Service) VoidRedeemBatch(ctx context.Context, id string, revoke bool, staffID, reason string) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
		if err := s.redeem.VoidRedeemBatch(ctx, id, staffID, strings.TrimSpace(reason)); err != nil {
			return err
		}
		if !revoke {
			return nil
		}
		ids, err := s.redeem.RedeemedAwards(ctx, id)
		if err != nil {
			return err
		}
		for _, awardID := range ids {
			if err := s.publisher.EnqueueAwardRevoke(ctx, awardID, id, staffID, strings.TrimSpace(reason)); err != nil {
				return err
			}
		}
		return nil
	})
}

// VoidRedeemCode 保留给已知明文的调用方；后台 HTTP 使用 VoidRedeemCodeByHash，避免操作日志记录明文。
func (s *Service) VoidRedeemCode(ctx context.Context, code string, revoke bool, staffID, reason string) error {
	normalized, ok := normalizeRedeemCode(code)
	if !ok {
		return ErrRedeemCodeInvalid
	}
	return s.VoidRedeemCodeByHash(ctx, hashRedeemCode(normalized), revoke, staffID, reason)
}

func (s *Service) VoidRedeemCodeByHash(ctx context.Context, hash string, revoke bool, staffID, reason string) error {
	hash = strings.ToLower(strings.TrimSpace(hash))
	decoded, err := hex.DecodeString(hash)
	if err != nil || len(decoded) != 32 {
		return ErrRedeemCodeInvalid
	}
	return s.uow.Run(ctx, func(ctx context.Context) error {
		c, err := s.redeem.VoidRedeemCode(ctx, hash, staffID, strings.TrimSpace(reason))
		if err != nil || !revoke || c.AwardID == "" {
			return err
		}
		return s.revokeAwardByID(ctx, c.AwardID, staffID, reason)
	})
}

// RevokeAwardFromBatch 是批次作废后的单授予任务；重复执行时已经收回的直接成功。
func (s *Service) RevokeAwardFromBatch(ctx context.Context, awardID, batchID, staffID, reason string) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
		a, err := s.awards.LockAward(ctx, awardID)
		if err != nil || a.RevokedAt != nil {
			return err
		}
		return s.revokeAwardWithCause(ctx, a, staffID, strings.TrimSpace(reason), "redeem_batch_void", batchID)
	})
}

// revokeAwardByID 加锁读出授予，还没收回的收回。必须在事务里调用。
func (s *Service) revokeAwardByID(ctx context.Context, id, staffID, reason string) error {
	a, err := s.awards.LockAward(ctx, id)
	if err != nil || a.RevokedAt != nil {
		return err
	}
	return s.revokeAward(ctx, a, staffID, strings.TrimSpace(reason))
}
