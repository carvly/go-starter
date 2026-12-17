package domain

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/events"
)

// RedeemBatchInput 是新建一批兑换码的参数（后台）。
type RedeemBatchInput struct {
	Name             string
	Purpose          RedeemPurpose
	Level            int
	Duration         string
	CodeCount        int
	OncePerUser      bool
	StartsAt         *time.Time
	ExpiresAt        *time.Time
	SettlePriceCents int64
	StaffID          string
	IdempotencyKey   string
}

type RedeemBatchFilter struct {
	Status []RedeemBatchStatus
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
	b := &RedeemBatch{
		ID: newID(), Name: strings.TrimSpace(in.Name), Purpose: in.Purpose, Level: in.Level, Duration: strings.TrimSpace(in.Duration),
		CodeCount: in.CodeCount, OncePerUser: in.OncePerUser, StartsAt: storedTime(in.StartsAt), ExpiresAt: storedTime(in.ExpiresAt),
		SettlePriceCents: in.SettlePriceCents,
		Status:           RedeemBatchActive, CreatedBy: in.StaffID, IdempotencyKey: in.IdempotencyKey,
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
	if err := s.requireLevel(b.Level); err != nil {
		return nil, nil, invalidRedeemBatch(err.Error())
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
	if existing.Name != b.Name || existing.Purpose != b.Purpose || existing.Level != b.Level || existing.Duration != b.Duration ||
		existing.CodeCount != b.CodeCount || existing.OncePerUser != b.OncePerUser || !equalTime(existing.StartsAt, b.StartsAt) ||
		!equalTime(existing.ExpiresAt, b.ExpiresAt) || existing.SettlePriceCents != b.SettlePriceCents {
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
		if err := s.memberships.LockUser(ctx, userID); err != nil {
			return err
		}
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
		// 判断不通过时整个事务回滚，码仍然可用。
		st, err := s.standing(ctx, userID, now)
		if err != nil {
			return err
		}
		if err := st.allowCard(b.Level); err != nil {
			return err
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
		a = &Award{ID: newID(), UserID: userID, Source: AwardRedeem, SourceRef: b.ID, Level: b.Level, Duration: b.Duration}
		if err := s.award(ctx, a, now); err != nil {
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
	before, err := s.redeem.GetRedeemCode(ctx, hash)
	if err != nil {
		return err
	}
	return s.uow.Run(ctx, func(ctx context.Context) error {
		// 先锁用户再改码（与兑换的锁顺序相同）：读到的码已兑换时，按兑换人加锁。
		if revoke && before.RedeemedBy != "" {
			if err := s.memberships.LockUser(ctx, before.RedeemedBy); err != nil {
				return err
			}
		}
		c, err := s.redeem.VoidRedeemCode(ctx, hash, staffID, strings.TrimSpace(reason))
		if err != nil || !revoke || c.AwardID == "" {
			return err
		}
		if c.RedeemedBy != before.RedeemedBy {
			if err := s.memberships.LockUser(ctx, c.RedeemedBy); err != nil {
				return err
			}
		}
		return s.voidAward(ctx, c.AwardID, staffID, reason, cause{Cause: CauseAwardRevoke, CauseID: c.AwardID, Reason: events.ReasonRevoked})
	})
}

// RevokeAwardFromBatch 是批次作废后的单授予任务；重复执行时已经收回的直接成功。
func (s *Service) RevokeAwardFromBatch(ctx context.Context, awardID, batchID, staffID, reason string) error {
	return s.inAwardUserLock(ctx, awardID, func(ctx context.Context) error {
		return s.voidAward(ctx, awardID, staffID, reason, cause{Cause: CauseBatchVoid, CauseID: batchID, Reason: events.ReasonRevoked})
	})
}
