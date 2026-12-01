package domain

import (
	"context"
	"strings"

	"app.local/internal/kit/page"
)

type UserEntitlementDetail struct {
	Segments    []*Segment
	ReclaimLogs []*ReclaimLog
}

func (s *Service) UserEntitlementDetail(ctx context.Context, userID string) (*UserEntitlementDetail, error) {
	segments, err := s.entitlements.UserSegments(ctx, userID)
	if err != nil {
		return nil, err
	}
	logs, err := s.reclaims.ReclaimLogsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &UserEntitlementDetail{Segments: segments, ReclaimLogs: logs}, nil
}

type UserQuota struct {
	Balances   []QuotaBalance
	Allowances []*Allowance
	Debts      []*Debt
}

func (s *Service) UserSegments(ctx context.Context, userID string) ([]*Segment, error) {
	return s.entitlements.UserSegments(ctx, userID)
}

func (s *Service) UserQuota(ctx context.Context, userID string) (*UserQuota, error) {
	balances, err := s.Balances(ctx, userID)
	if err != nil {
		return nil, err
	}
	allowances, err := s.quota.AllowancesByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	debts, err := s.quota.DebtsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &UserQuota{Balances: balances, Allowances: allowances, Debts: debts}, nil
}

func (s *Service) UserBuckets(ctx context.Context, userID string, remainingOnly bool, p page.Request) (page.Result[*Bucket], error) {
	return s.quota.UserBuckets(ctx, userID, remainingOnly, p)
}

// RevokeBucket 由员工作废桶的当前剩余。周期额度只作废这个桶，不停止后续周期的发放计划。
func (s *Service) RevokeBucket(ctx context.Context, id, staffID, reason string) (*Bucket, error) {
	var out *Bucket
	err := s.uow.Run(ctx, func(ctx context.Context) error {
		b, err := s.quota.GetBucket(ctx, id)
		if err != nil {
			return err
		}
		if err := s.quota.LockAccount(ctx, b.UserID, b.Key); err != nil {
			return err
		}
		b, err = s.quota.GetBucket(ctx, id)
		if err != nil {
			return err
		}
		if b.RevokedAt != nil || b.Remaining == 0 {
			out = b
			return nil
		}
		at := s.now()
		if err := s.quota.RevokeBucketByStaff(ctx, id, at, staffID, strings.TrimSpace(reason)); err != nil {
			return err
		}
		b.RevokedAt, b.RevokedBy, b.RevokeReason = &at, staffID, strings.TrimSpace(reason)
		src := Source{Type: b.SourceType, ID: b.SourceID, UserID: b.UserID}
		if b.SourceType == SourceAllowance {
			a, err := s.quota.GetAllowance(ctx, b.SourceID)
			if err != nil {
				return err
			}
			src.Type, src.ID = a.SourceType, a.SourceID
		}
		collector := &reclaimCollector{}
		collector.bucket("bucket_revoked", b, b.Remaining)
		if err := s.writeReclaimLog(ctx, src, "bucket_revoke", b.ID, collector); err != nil {
			return err
		}
		out = b
		return nil
	})
	return out, err
}
