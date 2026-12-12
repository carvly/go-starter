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

}
