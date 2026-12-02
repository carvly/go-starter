package domain

import "context"

// SubscriptionDeletionBlocker 在注销事务外先向渠道复核本人付费订阅。不可确认时 fail closed。
func (s *Service) SubscriptionDeletionBlocker(ctx context.Context, userID string) (string, error) {
	subscriptions, err := s.subscriptions.SubscriptionsByUser(ctx, userID)
	if err != nil {
		return "", err
	}
	for _, item := range subscriptions {
		if item.DeletedAt != nil || item.Ownership != OwnershipPurchased ||
			item.Status != SubscriptionActive && item.Status != SubscriptionGrace && item.Status != SubscriptionOnHold {
			continue
		}
		if err := s.SyncSubscription(ctx, item.ID); err != nil {
			return "billing_subscription_status_unknown", nil
		}
		sub, err := s.subscriptions.GetSubscription(ctx, item.ID)
		if err != nil {
			return "", err
		}
		if sub.AutoRenew && (sub.Status == SubscriptionActive || sub.Status == SubscriptionGrace || sub.Status == SubscriptionOnHold) {
			return "billing_active_subscription", nil
		}
	}
	return "", nil
}
