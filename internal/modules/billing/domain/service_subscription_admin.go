package domain

import (
	"context"
	"strings"

	"app.local/internal/kit/page"
)

func (s *Service) ListSubscriptions(ctx context.Context, filter SubscriptionFilter, p page.Request) (page.Result[*Subscription], error) {
	result, err := s.subscriptions.ListSubscriptions(ctx, filter, p)
	if err != nil {
		return page.Result[*Subscription]{}, err
	}
	for _, item := range result.Items {
		if err := s.decorateSubscription(ctx, item); err != nil {
			return page.Result[*Subscription]{}, err
		}
	}
	return result, nil
}

func (s *Service) SubscriptionDetail(ctx context.Context, id string) (*SubscriptionDetail, error) {
	sub, err := s.subscriptions.GetSubscription(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.decorateSubscription(ctx, sub); err != nil {
		return nil, err
	}
	detail := &SubscriptionDetail{Subscription: sub, Orders: []*Order{}, Revocations: []*StoreRevocation{}, Notifications: []*ChannelNotification{}, Issues: []*Issue{},
		Segments: []*Segment{}, Allowances: []*Allowance{}, Buckets: []*Bucket{}, ReclaimLogs: []*ReclaimLog{}}
	if detail.Orders, err = s.orders.OrdersBySubscription(ctx, id); err != nil {
		return nil, err
	}
	if detail.Revocations, err = s.subscriptions.RevocationsBySubscription(ctx, id); err != nil {
		return nil, err
	}
	if detail.Notifications, err = s.notifications.NotificationsByOriginalTransaction(ctx, sub.Channel, sub.ChannelRef); err != nil {
		return nil, err
	}
	issues, err := s.issues.IssuesByUser(ctx, sub.UserID)
	if err != nil {
		return nil, err
	}
	orderIDs, notificationIDs := map[string]bool{}, map[string]bool{}
	for _, order := range detail.Orders {
		orderIDs[order.ID] = true
	}
	for _, notification := range detail.Notifications {
		notificationIDs[notification.ID] = true
	}
	for _, issue := range issues {
		if orderIDs[issue.OrderID] || notificationIDs[issue.NotificationID] || strings.Contains(issue.DedupeKey, id) {
			detail.Issues = append(detail.Issues, issue)
		}
	}
	if detail.Segments, err = s.entitlements.SegmentsBySource(ctx, SourceSubscription, id); err != nil {
		return nil, err
	}
	if detail.Allowances, err = s.quota.ReadAllowancesBySource(ctx, SourceSubscription, id); err != nil {
		return nil, err
	}
	allowanceIDs := make([]string, len(detail.Allowances))
	for i, allowance := range detail.Allowances {
		allowanceIDs[i] = allowance.ID
	}
	if len(allowanceIDs) > 0 {
		if detail.Buckets, err = s.quota.ReadBucketsBySources(ctx, SourceAllowance, allowanceIDs); err != nil {
			return nil, err
		}
	}
	if detail.ReclaimLogs, err = s.reclaims.ReclaimLogsBySource(ctx, SourceSubscription, id); err != nil {
		return nil, err
	}
	return detail, nil
}
