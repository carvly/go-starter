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
	l := e.listing(e.product(topup100()), 100)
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
	if err != nil || detail.Order.ID != o.ID || len(detail.Buckets) != 1 {
		t.Fatalf("详情聚合发放和桶：%+v %v", detail, err)
	}
}

func TestAdmin_ClosedOrderSyncIsQueuedAndPays(t *testing.T) {
	e := newEnv(t)
	o := e.order(newUser(), e.listing(e.product(topup100()), 100), 1)
	e.advance(31 * time.Minute)
	if _, err := e.svc.CloseExpiredOrders(t.Context()); err != nil || e.orderStatus(o) != domain.OrderClosed {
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
	l := e.listing(e.product(topup100()), 100)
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

func TestAdmin_PartialRefundsHaveSeparateReclaimLogs(t *testing.T) {
	e := newEnv(t)
	p := addon2000()
	p.Code, p.Grants[0].OnRefund = "addon_prorated_logs", domain.RefundProrate
	p.PurchaseRequires = domain.Conditions{}
	o := e.buy(newUser(), e.listing(e.product(p), 2000), 1)
	e.refund(o, 500, 0)
	e.refund(o, 1500, 500)
	detail, err := e.svc.OrderDetail(t.Context(), o.ID)
	if err != nil || len(detail.ReclaimLogs) != 2 {
		t.Fatalf("两次退款各有一条记录：%+v %v", detail, err)
	}
	if detail.ReclaimLogs[0].Items[0].Kind != "bucket_reduced" || detail.ReclaimLogs[0].Items[0].PreviousRemaining != 2000 || detail.ReclaimLogs[0].Items[0].Remaining != 1500 ||
		detail.ReclaimLogs[1].Items[0].Kind != "bucket_revoked" || detail.ReclaimLogs[1].Items[0].PreviousRemaining != 1500 {
		t.Fatalf("各自记录前后剩余：%+v %+v", detail.ReclaimLogs[0].Items, detail.ReclaimLogs[1].Items)
	}
}

func TestAdmin_RevokeBucketOnlyAffectsCurrentPeriod(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	o := e.buy(user, e.listing(e.product(proMonthCard()), 5800), 2)
	p, _ := page.New(1, 20)
	buckets, err := e.svc.UserBuckets(t.Context(), user, true, p)
	if err != nil || len(buckets.Items) != 1 {
		t.Fatalf("用户的可用桶：%+v %v", buckets, err)
	}
	bucket := buckets.Items[0]
	staff := newUser()
	got, err := e.svc.RevokeBucket(t.Context(), bucket.ID, staff, "误发回收")
	if err != nil || got.RevokedBy != staff || got.RevokeReason != "误发回收" || e.balance(user, "credits").Total != 0 {
		t.Fatalf("回收当前桶：%+v %v", got, err)
	}
	if buckets, _ := e.svc.UserBuckets(t.Context(), user, true, p); len(buckets.Items) != 0 {
		t.Fatalf("默认不再返回已回收桶：%+v", buckets.Items)
	}
	quota, err := e.svc.UserQuota(t.Context(), user)
	if err != nil || len(quota.Allowances) != 1 || quota.Allowances[0].Suspended {
		t.Fatalf("周期计划没有停：%+v %v", quota, err)
	}
	if segments, err := e.svc.UserSegments(t.Context(), user); err != nil || len(segments) == 0 {
		t.Fatalf("全部时段：%+v %v", segments, err)
	}
	e.advance(31 * day)
	if _, err := e.svc.IssueDueAllowances(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := e.balance(user, "credits").Total; got != 5000 {
		t.Fatalf("下个周期照常发放：%d", got)
	}
	if _, err := e.svc.RevokeBucket(t.Context(), bucket.ID, staff, "重复"); err != nil {
		t.Fatal(err)
	}
	logs, err := e.svc.ReclaimLogsBySource(t.Context(), domain.SourceOrder, o.ID)
	if err != nil || len(logs) != 1 || logs[0].CauseType != "bucket_revoke" || logs[0].CauseID != bucket.ID {
		t.Fatalf("回收留一条记录，重复回收不新增：%+v %v", logs, err)
	}
}
