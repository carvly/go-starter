package domaintest

import (
	"testing"
	"time"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
)

func adminReadContract(t *testing.T, s Stores) {
	ctx := t.Context()
	now := time.Now().Truncate(time.Microsecond)
	user, other := id(), id()
	product, order := id(), id()
	first := validOrder(user)
	first.ID, first.ProductID, first.CreatedAt = order, product, now
	second := validOrder(other)
	second.ProductID = product
	check(t, s.Orders.Create(ctx, first))
	check(t, s.Orders.Create(ctx, second))
	check(t, s.Orders.MarkPaid(ctx, first.ID, "txn-admin", now, domain.FulfillmentDelivered))
	pg, _ := page.New(1, 1)
	orders, err := s.Orders.ListOrders(ctx, domain.OrderFilter{UserID: user, OrderID: order, ChannelTxnID: "txn-admin", ProductID: product,
		Status: []domain.OrderStatus{domain.OrderPaid}, Channel: []string{"wechatpay"}, CreatedAtFrom: ptr(now.Add(-time.Hour)), CreatedAtTo: ptr(now.Add(time.Hour))},
		page.Sort{Field: "created_at", Desc: true}, pg)
	check(t, err)
	if orders.Total != 1 || len(orders.Items) != 1 || orders.Items[0].ID != order {
		t.Fatalf("订单组合筛选：%+v", orders)
	}
	all, err := s.Orders.ListOrders(ctx, domain.OrderFilter{}, page.Sort{Field: "created_at", Desc: true}, pg)
	check(t, err)
	if all.Total != 2 || len(all.Items) != 1 {
		t.Fatalf("订单页码分页：%+v", all)
	}

	r := &domain.Refund{ID: id(), OrderID: order, UserID: user, Channel: "wechatpay", AmountCents: 100, Currency: "CNY", Status: domain.RefundPending, Note: "内部", AmountKnown: true}
	check(t, s.Refunds.CreateRefund(ctx, r))
	refunds, err := s.Refunds.ListRefunds(ctx, domain.RefundFilter{UserID: user, OrderID: order, Status: []domain.RefundStatus{domain.RefundPending}, Channel: []string{"wechatpay"}},
		page.Sort{Field: "created_at", Desc: true}, pg)
	check(t, err)
	if refunds.Total != 1 || refunds.Items[0].Note != "内部" {
		t.Fatalf("退款筛选：%+v", refunds)
	}

	stuck := &domain.ChannelNotification{ID: id(), Channel: "wechatpay", Status: domain.NotificationPending, ReceivedAt: now.Add(-2 * time.Hour),
		Notification: domain.Notification{NotificationID: "stuck", OrderNumber: first.Number()}}
	done := &domain.ChannelNotification{ID: id(), Channel: "wechatpay", Status: domain.NotificationDone, ReceivedAt: now,
		Notification: domain.Notification{NotificationID: "done", OrderNumber: first.Number()}}
	for _, n := range []*domain.ChannelNotification{stuck, done} {
		_, err = s.Notifications.InsertNotification(ctx, n)
		check(t, err)
	}
	gotNotification, err := s.Notifications.GetNotification(ctx, stuck.ID)
	check(t, err)
	if gotNotification.Notification.OrderNumber != first.Number() {
		t.Fatalf("通知详情：%+v", gotNotification)
	}
	notifications, err := s.Notifications.ListNotifications(ctx, domain.NotificationFilter{Stuck: true, Status: []domain.NotificationStatus{domain.NotificationPending},
		StuckBefore: now.Add(-time.Hour), OrderNumber: first.Number()}, pg)
	check(t, err)
	if notifications.Total != 1 || notifications.Items[0].ID != stuck.ID {
		t.Fatalf("卡住通知筛选：%+v", notifications)
	}
	byOrder, err := s.Notifications.NotificationsByOrder(ctx, first.Number())
	check(t, err)
	if len(byOrder) != 2 {
		t.Fatalf("订单通知：%+v", byOrder)
	}

	segment := &domain.Segment{ID: id(), ProductID: product, UserID: user, Type: domain.EntitlementTier, Name: "plan", Level: 2,
		SourceType: domain.SourceOrder, SourceID: order, StartsAt: now}
	check(t, s.Entitlements.InsertSegment(ctx, segment))
	check(t, s.Entitlements.InsertSegment(ctx, &domain.Segment{ID: id(), ProductID: product, UserID: other, Type: domain.EntitlementTier, Name: "plan", Level: 1,
		SourceType: domain.SourceOrder, SourceID: second.ID, StartsAt: now}))
	segments, err := s.Entitlements.UserSegments(ctx, user)
	check(t, err)
	if len(segments) != 1 || segments[0].ID != segment.ID {
		t.Fatalf("用户全部时段：%+v", segments)
	}
	allowance := &domain.Allowance{ID: id(), UserID: user, Key: "credits", Amount: 100, Per: "P1M", SourceType: domain.SourceOrder, SourceID: order,
		AnchorAt: now, NextAt: now, EndsAt: now.AddDate(0, 1, 0)}
	check(t, s.Quota.CreateAllowance(ctx, allowance))
	readAllowances, err := s.Quota.ReadAllowancesBySource(ctx, domain.SourceOrder, order)
	check(t, err)
	if len(readAllowances) != 1 || readAllowances[0].ID != allowance.ID {
		t.Fatalf("事务外读取来源计划：%+v", readAllowances)
	}
	gotAllowance, err := s.Quota.GetAllowance(ctx, allowance.ID)
	check(t, err)
	same(t, "按计划 ID 读取", allowance, gotAllowance)
	byUser, err := s.Quota.AllowancesByUser(ctx, user)
	check(t, err)
	if len(byUser) != 1 {
		t.Fatalf("用户计划：%+v", byUser)
	}

	available := &domain.Bucket{ID: id(), UserID: user, Key: "credits", Kind: domain.BucketPeriod, SourceType: domain.SourceAllowance, SourceID: allowance.ID,
		Granted: 100, Remaining: 100, StartsAt: now}
	revokedAt := now
	revoked := &domain.Bucket{ID: id(), UserID: user, Key: "credits", Kind: domain.BucketAddon, SourceType: domain.SourceOrder, SourceID: order,
		Granted: 10, Remaining: 10, StartsAt: now, RevokedAt: &revokedAt}
	for _, b := range []*domain.Bucket{available, revoked} {
		_, err = s.Quota.InsertBucket(ctx, b)
		check(t, err)
	}
	direct, err := s.Quota.ReadBucketsBySources(ctx, domain.SourceOrder, []string{order})
	check(t, err)
	periodic, err := s.Quota.ReadBucketsBySources(ctx, domain.SourceAllowance, []string{allowance.ID})
	check(t, err)
	if len(direct) != 1 || len(periodic) != 1 {
		t.Fatalf("事务外读取直接桶和周期桶：%+v %+v", direct, periodic)
	}
	if empty, err := s.Quota.ReadBucketsBySources(ctx, domain.SourceOrder, nil); err != nil || len(empty) != 0 {
		t.Fatalf("空来源不查询：%+v %v", empty, err)
	}
	remaining, err := s.Quota.UserBuckets(ctx, user, true, pg)
	check(t, err)
	everything, err := s.Quota.UserBuckets(ctx, user, false, pg)
	check(t, err)
	if remaining.Total != 1 || remaining.Items[0].ID != available.ID || everything.Total != 2 || len(everything.Items) != 1 {
		t.Fatalf("用户桶筛选与分页：%+v %+v", remaining, everything)
	}

	log1 := &domain.ReclaimLog{ID: id(), UserID: user, SourceType: domain.SourceOrder, SourceID: order, CauseType: "refund", CauseID: r.ID,
		Items: []domain.ReclaimItem{{Kind: "bucket_revoked", ID: revoked.ID, Name: "credits", PreviousRemaining: 10, Remaining: 10}}}
	log2 := &domain.ReclaimLog{ID: id(), UserID: user, SourceType: domain.SourceAward, SourceID: id(), CauseType: "award_revoke", CauseID: id(),
		Items: []domain.ReclaimItem{{Kind: "segment_deleted", ID: segment.ID}}}
	check(t, s.Reclaims.CreateReclaimLog(ctx, log1))
	check(t, s.Reclaims.CreateReclaimLog(ctx, log2))
	bySource, err := s.Reclaims.ReclaimLogsBySource(ctx, domain.SourceOrder, order)
	check(t, err)
	byCause, err := s.Reclaims.ReclaimLogsByCause(ctx, "refund", r.ID)
	check(t, err)
	byUserLogs, err := s.Reclaims.ReclaimLogsByUser(ctx, user)
	check(t, err)
	if len(bySource) != 1 || len(byCause) != 1 || bySource[0].Items[0].PreviousRemaining != 10 || len(byUserLogs) != 2 {
		t.Fatalf("收回日志按来源、原因和用户读取：%+v %+v %+v", bySource, byCause, byUserLogs)
	}
}
