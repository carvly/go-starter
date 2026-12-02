package domain

import (
	"context"
	"log/slog"
)

// DeleteUserData 删除已注销用户在 billing 里的权益和额度数据（档位与功能时段、快照、发放计划、额度桶、欠额）。订单和
// 用量记录是财务记录，只存 user_id，保留。幂等：注销事件的 worker 和每日清扫共用它。
func (s *Service) DeleteUserData(ctx context.Context, userID string) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
		if err := s.entitlements.LockUser(ctx, userID); err != nil {
			return err
		}
		subscriptions, err := s.subscriptions.SubscriptionsByUser(ctx, userID)
		if err != nil {
			return err
		}
		now := s.now()
		for _, item := range subscriptions {
			sub, err := s.subscriptions.LockSubscription(ctx, item.ID)
			if err != nil {
				return err
			}
			sub.AutoRenew, sub.Status, sub.DeletedAt, sub.NextSyncAt = false, SubscriptionExpired, &now, nil
			sub.EndedAt = &now
			if err := s.subscriptions.SaveSubscription(ctx, sub); err != nil {
				return err
			}
		}
		return s.userData.DeleteUserData(ctx, userID)
	})
}

// SweepDeletedUsers 分批遍历有权益或额度数据的用户，删除其中已注销或已不存在的，补偿注销事件因滚动部署或重试耗尽
// 漏掉的清理。返回删除了多少个用户的数据。
func (s *Service) SweepDeletedUsers(ctx context.Context) (int, error) {
	const batch = 500
	after, n := "", 0
	for {
		ids, err := s.userData.UserIDsAfter(ctx, after, batch)
		if err != nil || len(ids) == 0 {
			return n, err
		}
		live, err := s.users.LiveUsers(ctx, ids)
		if err != nil {
			return n, err
		}
		for _, id := range ids {
			if live[id] {
				continue
			}
			if err := s.DeleteUserData(ctx, id); err != nil {
				return n, err
			}
			n++
		}
		if len(ids) < batch {
			if n > 0 {
				s.log().InfoContext(ctx, "billing: swept data of deleted users", slog.Int("users", n))
			}
			return n, nil
		}
		after = ids[len(ids)-1]
	}
}

// TopupBalances 是用户还没用完的充值余额（额度 key → 剩余），没有时为空。充值是用户花钱买的、永不过期，注销前要用户确认放弃
// （经组合根适配成 user 的注销前置检查）。
func (s *Service) TopupBalances(ctx context.Context, userID string) (map[string]int64, error) {
	bs, err := s.Balances(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, b := range bs {
		if n := b.ByKind[BucketTopup]; n > 0 {
			out[b.Key] = n
		}
	}
	return out, nil
}
