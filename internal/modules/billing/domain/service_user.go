package domain

import (
	"context"
	"log/slog"
)

// DeleteUserData 删除已注销用户在 billing 里的会员数据（时长、时段、快照、变动记录）。订单、授予记录是财务和运营记录，
// 只存 user_id，保留。幂等：注销事件的 worker 和每日清扫共用它。
func (s *Service) DeleteUserData(ctx context.Context, userID string) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
		if err := s.memberships.LockUser(ctx, userID); err != nil {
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

// SweepDeletedUsers 分批遍历有会员数据的用户，删除其中已注销或已不存在的，补偿注销事件因滚动部署或重试耗尽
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
