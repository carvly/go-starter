package domain

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"uuid"

	"app.local/internal/modules/billing/events"
)

// maxCatchUpPeriods 是一次最多补发的周期数：定时任务停了很久时逐次补齐，不在一个事务里发太多。
const maxCatchUpPeriods = 24

// addBucket 入账一个额度桶：先按欠额产生的先后用它抵扣，再把剩余作为可用额度。周期桶重复入账（同一计划同一周期）时
// 什么也不做。必须在事务里调用。
func (s *Service) addBucket(ctx context.Context, b *Bucket) error {
	if err := s.quota.LockAccount(ctx, b.UserID, b.Key); err != nil {
		return err
	}
	inserted, err := s.quota.InsertBucket(ctx, b)
	if err != nil || !inserted {
		return err
	}
	debts, err := s.quota.OpenDebts(ctx, b.UserID, b.Key)
	if err != nil || len(debts) == 0 {
		return err
	}
	var allocs []Allocation
	for _, d := range debts {
		if b.Remaining == 0 {
			break
		}
		n := min(d.Remaining, b.Remaining)
		d.Remaining -= n
		b.Remaining -= n
		allocs = append(allocs, Allocation{UsageID: d.UsageID, BucketID: b.ID, Amount: n})
		if err := s.quota.SetDebtRemaining(ctx, d.UsageID, d.Remaining); err != nil {
			return err
		}
	}
	if err := s.quota.InsertAllocations(ctx, allocs); err != nil {
		return err
	}
	return s.quota.SetBucketRemaining(ctx, b.ID, b.Remaining)
}

// issueAllowance 发放计划已到期的周期（定时任务停过时一并补齐），必须在事务里调用。入账路径和定时任务都调它，
// 周期桶按 (计划, 周期起点) 唯一，谁先到都只发一次。
func (s *Service) issueAllowance(ctx context.Context, id string) error {
	a, err := s.quota.LockAllowance(ctx, id)
	if err != nil {
		return err
	}
	per, err := ParsePeriod(a.Per)
	if err != nil {
		return fmt.Errorf("billing: allowance %s has invalid per: %w", a.ID, err)
	}
	now := s.now()
	issued := 0
	for a.due(now) && issued < maxCatchUpPeriods {
		if err := s.addBucket(ctx, a.nextPeriod(per, s.cfg.Location, newID)); err != nil {
			return err
		}
		issued++
	}
	if issued == 0 {
		return nil
	}
	return s.quota.SaveAllowance(ctx, a)
}

// IssueDueAllowances 发放所有到期的周期额度，由定时任务调用。每个计划一个事务，按 sweep 的做法跳过失败的计划。
// 返回成功处理的计划数。
func (s *Service) IssueDueAllowances(ctx context.Context) (int, error) {
	ids, err := s.quota.DueAllowances(ctx, s.now(), dueBatch)
	if err != nil {
		return 0, err
	}
	return sweep(ctx, ids, func(ctx context.Context, id string) error {
		err := s.uow.Run(ctx, func(ctx context.Context) error { return s.issueAllowance(ctx, id) })
		if err != nil {
			s.log().ErrorContext(ctx, "billing: issue allowance failed", slog.String("allowance_id", id), slog.Any("error", err))
		}
		return err
	})
}

// RecordUsage 按计量项的费率给一笔用量计价，再从用户在用量发生时刻可用的桶里按扣减顺序扣减，不够的部分记为欠额。
// 按 UsageID 幂等。计量项或费率还没配置时返回错误，交给队列重试（配置补上后自动扣减）；事件本身不合法时记录错误后丢弃，
// 重试也不会变好。
func (s *Service) RecordUsage(ctx context.Context, e events.UsageRecorded) error {
	usageID, okID := normalizeUUID(e.UsageID)
	userID, okUser := normalizeUUID(e.UserID)
	if !okID || !okUser || e.Quantity <= 0 || e.OccurredAt.IsZero() || e.Meter == "" {
		s.log().ErrorContext(ctx, "billing: dropped invalid usage event",
			slog.String("usage_id", e.UsageID), slog.String("meter", e.Meter), slog.Int64("quantity", e.Quantity))
		return nil
	}
	meter, rate, err := s.rateFor(ctx, userID, e.Meter, e.OccurredAt)
	if err != nil {
		return err
	}
	amount, ok := rate.price(e.Quantity)
	if !ok {
		s.log().ErrorContext(ctx, "billing: dropped usage whose price overflows",
			slog.String("usage_id", usageID), slog.String("meter", e.Meter), slog.Int64("quantity", e.Quantity))
		return nil
	}
	return s.uow.Run(ctx, func(ctx context.Context) error {
		if err := s.quota.LockAccount(ctx, userID, meter.Quota); err != nil {
			return err
		}
		buckets, err := s.quota.UsableBuckets(ctx, userID, meter.Quota, e.OccurredAt)
		if err != nil {
			return err
		}
		sortForDeduction(buckets)
		allocs, changed, rest := allocate(usageID, buckets, amount)
		inserted, err := s.quota.InsertUsage(ctx, &Usage{
			UsageID: usageID, UserID: userID, Key: meter.Quota, Meter: meter.Name, Quantity: e.Quantity,
			RateID: rate.ID, Amount: amount, Overdraft: rest, OccurredAt: e.OccurredAt,
		})
		if err != nil || !inserted {
			return err
		}
		for _, b := range changed {
			if err := s.quota.SetBucketRemaining(ctx, b.ID, b.Remaining); err != nil {
				return err
			}
		}
		if err := s.quota.InsertAllocations(ctx, allocs); err != nil {
			return err
		}
		if rest == 0 {
			return nil
		}
		return s.quota.InsertDebt(ctx, &Debt{UsageID: usageID, UserID: userID, Key: meter.Quota, Amount: rest, Remaining: rest})
	})
}

// rateFor 选 at 时适用的费率：按用户在 at 时的档位（取自档位时段，不取当前快照）选专属费率，没有就用通用费率。
func (s *Service) rateFor(ctx context.Context, userID, meterCode string, at time.Time) (MeterDefinition, *Rate, error) {
	meter, err := s.requireMeter(meterCode)
	if err != nil {
		return meter, nil, fmt.Errorf("%w: meter %q is not registered", ErrUnpriceable, meterCode)
	}
	level := 0
	if meter.TierGroup != "" {
		segs, err := s.entitlements.Segments(ctx, userID, EntitlementTier, meter.TierGroup)
		if err != nil {
			return meter, nil, err
		}
		level = levelAt(segs, at)
	}
	rates, err := s.meters.Rates(ctx, meterCode)
	if err != nil {
		return meter, nil, err
	}
	rate := pickRate(rates, level, at)
	if rate == nil {
		return meter, nil, fmt.Errorf("%w: meter %q has no rate effective at %s", ErrUnpriceable, meterCode, at.Format(time.RFC3339))
	}
	return meter, rate, nil
}

// Quote 按当前费率估算一笔用量要扣多少额度，供业务模块做"可用 ≥ 预估"的检查和前端展示。
func (s *Service) Quote(ctx context.Context, userID, meterCode string, quantity int64) (int64, error) {
	if _, err := s.requireMeter(meterCode); err != nil {
		return 0, mustRegistered("meter", meterCode, false)
	}
	if quantity <= 0 {
		return 0, ErrQuantityInvalid
	}
	_, rate, err := s.rateFor(ctx, userID, meterCode, s.now())
	if err != nil {
		return 0, err
	}
	amount, ok := rate.price(quantity)
	if !ok {
		return 0, ErrQuantityInvalid
	}
	return amount, nil
}

// Balances 是用户每个额度 key 的余额，按 key 排序。
func (s *Service) Balances(ctx context.Context, userID string) ([]QuotaBalance, error) {
	now := s.now()
	buckets, err := s.quota.Buckets(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	debts, err := s.quota.DebtTotals(ctx, userID)
	if err != nil {
		return nil, err
	}
	byKey := map[string][]*Bucket{}
	for _, b := range buckets {
		byKey[b.Key] = append(byKey[b.Key], b)
	}
	for k := range debts {
		if _, ok := byKey[k]; !ok {
			byKey[k] = nil
		}
	}
	out := make([]QuotaBalance, 0, len(byKey))
	for k, bs := range byKey {
		out = append(out, balanceOf(k, bs, debts[k], now))
	}
	sortBalances(out)
	return out, nil
}

// Available 是用户现在能用的额度：余额减去欠额，不为负。业务模块在执行之前、事务之外调用它判断能不能用；查与扣之间
// 的并发窗口可能让余额略微透支，透支记为欠额，下一笔额度入账时先抵扣。
func (s *Service) Available(ctx context.Context, userID, key string) (int64, error) {
	if err := mustRegistered("quota", key, s.requireQuota(key) == nil); err != nil {
		return 0, err
	}
	bs, err := s.Balances(ctx, userID)
	if err != nil {
		return 0, err
	}
	for _, b := range bs {
		if b.Key == key {
			return max(b.Total-b.Debt, 0), nil
		}
	}
	return 0, nil
}

// Usages 是用户的扣减记录，cursor 分页。
func (s *Service) Usages(ctx context.Context, userID, cursor string, limit int) ([]*Usage, string, error) {
	return s.quota.PageUsages(ctx, userID, cursor, normalizeLimit(limit))
}

func normalizeUUID(s string) (string, bool) {
	u, err := uuid.Parse(strings.TrimSpace(s))
	if err != nil {
		return "", false
	}
	return u.String(), true
}
