package domain_test

import (
	"errors"
	"testing"
	"time"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
)

func TestAdmin_OrderListAndDetail(t *testing.T) {
	e := newEnv(t)
	l := e.listing(e.product(payCard()), 100)
	o := e.buy(newUser(), l, 1)
	p, _ := page.New(1, 20)
	orders, err := e.svc.ListOrders(t.Context(), domain.OrderFilter{OrderNumber: o.Number(), Status: []domain.OrderStatus{domain.OrderPaid}}, page.Sort{Field: "created_at", Desc: true}, p)
	if err != nil || len(orders.Items) != 1 || orders.Items[0].ID != o.ID {
		t.Fatalf("按订单号和状态筛选：%+v %v", orders, err)
	}
	empty, err := e.svc.ListOrders(t.Context(), domain.OrderFilter{OrderNumber: "not-a-number"}, page.Sort{Field: "created_at", Desc: true}, p)
	if err != nil || len(empty.Items) != 0 || empty.Total != 0 {
		t.Fatalf("不合法的完整订单号只是查不到：%+v %v", empty, err)
	}
	detail, err := e.svc.OrderDetail(t.Context(), o.ID)
	if err != nil || detail.Order.ID != o.ID || detail.Term == nil || len(detail.Segments) != 1 || len(detail.Changes) != 1 {
		t.Fatalf("详情聚合时长、时段和变动记录：%+v %v", detail, err)
	}
}

func TestAdmin_ClosedOrderSyncIsQueuedAndPays(t *testing.T) {
	e := newEnv(t)
	o := e.order(newUser(), e.listing(e.product(payCard()), 100), 1)
	e.advance(31 * time.Minute)
	if _, err := e.runOrderSweep(); err != nil || e.orderStatus(o) != domain.OrderClosed {
		t.Fatal(err)
	}
	before := len(e.pub.OrderSyncs)
	if err := e.svc.RequestOrderSync(t.Context(), o.ID); err != nil || len(e.pub.OrderSyncs) != before+1 {
		t.Fatalf("后台只入队：%v", err)
	}
	e.pay.Pay(o.Number(), e.paidBy(o, "closed-paid"))
	if err := e.svc.SyncOrder(t.Context(), o.ID); err != nil || e.orderStatus(o) != domain.OrderPaid {
		t.Fatalf("关单后已付由同步任务入账：%v", err)
	}
}

func TestAdmin_NotificationRetry(t *testing.T) {
	e := newEnv(t)
	l := e.listing(e.product(payCard()), 100)
	failed := e.order(newUser(), l, 1)
	stuck := e.order(newUser(), l, 1)
	e.notify("failed", failed, e.paidBy(failed, "t1"))
	e.notify("stuck", stuck, e.paidBy(stuck, "t2"))
	ids := e.pub.ChannelNotifications
	if err := e.svc.FailChannelNotification(t.Context(), ids[0], "bad"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RetryNotification(t.Context(), ids[0]); err != nil {
		t.Fatal(err)
	}
	n, err := e.svc.GetNotification(t.Context(), ids[0])
	if err != nil || n.Status != domain.NotificationPending || n.Error != "" || n.ProcessedAt != nil {
		t.Fatalf("失败通知重新打开：%+v %v", n, err)
	}
	if err := e.svc.RetryNotification(t.Context(), ids[1]); !errors.Is(err, domain.ErrNotificationNotRetryable) {
		t.Fatalf("还没卡住不能重试：%v", err)
	}
	e.advance(2 * time.Hour)
	if err := e.svc.RetryNotification(t.Context(), ids[1]); err != nil {
		t.Fatal(err)
	}
	p, _ := page.New(1, 20)
	list, err := e.svc.ListNotifications(t.Context(), domain.NotificationFilter{Stuck: true}, p)
	if err != nil || list.Total != 2 {
		t.Fatalf("卡住筛选：%+v %v", list, err)
	}
	if err := e.svc.FailChannelNotification(t.Context(), ids[0], "again"); err == nil {
		// 已入队但尚未执行的通知仍可被最后一次失败收口；这里只验证状态恢复路径仍可重复。
		if err := e.svc.RetryNotification(t.Context(), ids[0]); err != nil {
			t.Fatal(err)
		}
	}
}

// IsMember 与 Level 同一份计算：买了卡是会员；卡到期后不是；从没买过不是。
func TestIsMember_FollowsLevel(t *testing.T) {
	e := newEnv(t)
	member, never := newUser(), newUser()
	isMember := func(user string) bool {
		t.Helper()
		ok, err := e.svc.IsMember(t.Context(), user)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	e.buy(member, e.listing(e.product(proMonthCard()), 2000), 1)
	if !isMember(member) || isMember(never) {
		t.Fatal("买了卡是会员，没买过不是")
	}
	e.advance(40 * 24 * time.Hour)
	if isMember(member) {
		t.Error("卡到期后不再是会员")
	}
}

// 卡用完后全额退款只退钱：时长没有可收回的，不记收回、不留变动；订单详情里的时长是"已用完"。
func TestAdmin_RefundAfterTermUsedUp(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	o := e.buy(user, e.listing(e.product(proMonthCard()), 2000), 1)
	e.advance(40 * 24 * time.Hour)
	e.refund(o, 2000, 0)
	detail, err := e.svc.OrderDetail(t.Context(), o.ID)
	if err != nil || len(detail.Changes) != 1 || detail.Changes[0].Kind != domain.ChangeAdded {
		t.Fatalf("只有加入的一条：%+v %v", detail.Changes, err)
	}
	if detail.Term.RevokedAt != nil || detail.TermRemaining == nil || *detail.TermRemaining != 0 {
		t.Fatalf("时长是已用完，不是已收回：%+v %v", detail.Term, detail.TermRemaining)
	}
}

// 部分退款只退钱，不动时长；之后全额退款收回，只在收回时记一条变动记录（起因是那笔退款）。
func TestAdmin_PartialThenFullRefund(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	o := e.buy(user, e.listing(e.product(proMonthCard()), 2000), 1)
	e.refund(o, 500, 0)
	if e.level(user) != 2 || !e.delivered(o) {
		t.Fatal("部分退款只退钱")
	}
	e.refund(o, 1500, 500)
	if e.level(user) != 0 || e.delivered(o) {
		t.Fatal("退完后收回")
	}
	detail, err := e.svc.OrderDetail(t.Context(), o.ID)
	if err != nil || len(detail.Changes) != 2 || detail.Changes[0].Kind != domain.ChangeAdded || detail.Changes[1].Kind != domain.ChangeRevoked ||
		detail.Changes[1].Cause != domain.CauseRefund {
		t.Fatalf("加入一条、收回一条：%+v %v", detail.Changes, err)
	}
}
