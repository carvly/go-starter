package domaintest

import (
	"context"
	"testing"
	"time"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
)

func subscriptionContract(t *testing.T, s Stores) {
	ctx := t.Context()
	user := id()
	v := &domain.Subscription{
		ID: id(), UserID: user, ProductID: id(), TierGroup: "plan", Channel: "apple", ChannelApp: "com.example.app",
		ChannelRef: "original-1", ChannelGroup: "group-1", Status: domain.SubscriptionActive, AutoRenew: true,
		Ownership: domain.OwnershipPurchased, CurrentTransactionID: "txn-1", CurrentPeriodStart: base,
		CurrentPeriodEnd: base.AddDate(0, 1, 0), ObservedAt: base,
	}
	check(t, s.Subscriptions.CreateSubscription(ctx, v))
	got, err := s.Subscriptions.GetSubscription(ctx, v.ID)
	check(t, err)
	same(t, "订阅", v, got)
	dup := *v
	dup.ID = id()
	wantErr(t, s.Subscriptions.CreateSubscription(ctx, &dup), domain.ErrSubscriptionTaken)
	byRef, err := s.Subscriptions.SubscriptionByChannelRef(ctx, "apple", v.ChannelApp, v.ChannelRef)
	check(t, err)
	if byRef.ID != v.ID {
		t.Fatal("SubscriptionByChannelRef")
	}
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		locked, err := s.Subscriptions.LockSubscriptionByChannelRef(ctx, v.Channel, v.ChannelApp, v.ChannelRef)
		if err != nil {
			return err
		}
		locked.Status, locked.AutoRenew, locked.HistoryRevision = domain.SubscriptionGrace, false, "revision-1"
		locked.GraceUntil = ptr(base.AddDate(0, 1, 10))
		return s.Subscriptions.SaveSubscription(ctx, locked)
	}))
	got, _ = s.Subscriptions.GetSubscription(ctx, v.ID)
	if got.Status != domain.SubscriptionGrace || got.AutoRenew || got.HistoryRevision != "revision-1" || got.GraceUntil == nil {
		t.Fatalf("SaveSubscription：%+v", got)
	}
	for range 2 {
		x := *v
		x.ID, x.ChannelRef = id(), id()
		check(t, s.Subscriptions.CreateSubscription(ctx, &x))
	}
	items, next, err := s.Subscriptions.PageSubscriptionsByUser(ctx, user, "", 2)
	check(t, err)
	if len(items) != 2 || next == "" {
		t.Fatalf("订阅第一页：%d %q", len(items), next)
	}
	rest, _, err := s.Subscriptions.PageSubscriptionsByUser(ctx, user, next, 2)
	check(t, err)
	if len(rest) != 1 || rest[0].ID == items[0].ID || rest[0].ID == items[1].ID {
		t.Fatalf("订阅第二页：%+v", rest)
	}
	pg, err := page.New(1, 10)
	check(t, err)
	no := false
	listed, err := s.Subscriptions.ListSubscriptions(ctx, domain.SubscriptionFilter{UserID: user, AutoRenew: &no}, pg)
	check(t, err)
	if len(listed.Items) != 1 || listed.Items[0].ID != v.ID {
		t.Fatalf("后台订阅筛选：%+v", listed.Items)
	}
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		locked, err := s.Subscriptions.LockSubscription(ctx, v.ID)
		if err != nil {
			return err
		}
		at := base.Add(-time.Minute)
		locked.NextSyncAt = &at
		return s.Subscriptions.SaveSubscription(ctx, locked)
	}))
	due, err := s.Subscriptions.DueSubscriptions(ctx, base, 10)
	check(t, err)
	if len(due) != 1 || due[0] != v.ID {
		t.Fatalf("DueSubscriptions：%v", due)
	}
}

func storeRepositoryContract(t *testing.T, s Stores) {
	ctx := t.Context()
	user := id()
	p := validProduct()
	p.Kind = domain.ProductSubscription
	check(t, s.Catalog.CreateProduct(ctx, p))
	l := &domain.Listing{ID: id(), ProductID: p.ID, Channel: "apple", ChannelApp: "com.example.app",
		ExternalRef: map[string]string{"productId": "pro.monthly"}, PriceSource: domain.PriceChannel, Status: domain.ListingArchived}
	check(t, s.Catalog.CreateListing(ctx, l))
	mapped, err := s.Catalog.ListingByExternalRef(ctx, l.Channel, l.ChannelApp, l.ExternalKey())
	check(t, err)
	if mapped.ID != l.ID || mapped.Status != domain.ListingArchived {
		t.Fatalf("历史商品映射：%+v", mapped)
	}

	sub := &domain.Subscription{ID: id(), UserID: user, ProductID: p.ID, TierGroup: "plan", Channel: "apple", ChannelApp: l.ChannelApp,
		ChannelRef: "original-store", ChannelGroup: "group", Status: domain.SubscriptionActive, Ownership: domain.OwnershipPurchased,
		CurrentTransactionID: "store-txn", CurrentPeriodStart: base, CurrentPeriodEnd: base.AddDate(0, 1, 0), ObservedAt: base}
	check(t, s.Subscriptions.CreateSubscription(ctx, sub))
	o := validOrder(user)
	o.Channel, o.ChannelApp, o.ProductID, o.ProductCode, o.ListingID = "apple", l.ChannelApp, p.ID, p.Code, l.ID
	check(t, s.Orders.Create(ctx, o))
	paidAt := base.Add(time.Minute)
	o.Status, o.ChannelTxnID, o.PaidAt = domain.OrderPaid, "store-txn", &paidAt
	o.SubscriptionID, o.PeriodStart, o.PeriodEnd = sub.ID, &sub.CurrentPeriodStart, &sub.CurrentPeriodEnd
	o.Origin, o.Ownership, o.AmountKnown = domain.OrderOriginChannel, domain.OwnershipFamilyShared, false
	o.ListAmountCents, o.AmountCents, o.Currency, o.CreatedAt = 0, 0, "", paidAt
	check(t, s.Orders.SaveStoreOrder(ctx, o))
	byTxn, err := s.Orders.OrderByChannelTxn(ctx, "apple", "store-txn")
	check(t, err)
	if byTxn.ID != o.ID || byTxn.AmountKnown || byTxn.Currency != "" || !byTxn.CreatedAt.Equal(paidAt) {
		t.Fatalf("商店订单：%+v", byTxn)
	}
	orders, err := s.Orders.OrdersBySubscription(ctx, sub.ID)
	check(t, err)
	if len(orders) != 1 || orders[0].ID != o.ID {
		t.Fatalf("OrdersBySubscription：%+v", orders)
	}
	revocation := &domain.StoreRevocation{ID: id(), OrderID: o.ID, UserID: user, Channel: "apple", TransactionID: "store-txn",
		ObservedAt: base.Add(2 * time.Hour), RevokedAt: base.Add(time.Hour)}
	applied, err := s.Subscriptions.RecordRevocation(ctx, revocation)
	check(t, err)
	if !applied {
		t.Fatal("首次撤销应生效")
	}
	applied, err = s.Subscriptions.RecordRevocation(ctx, revocation)
	check(t, err)
	if applied {
		t.Fatal("重复撤销应幂等")
	}
	revocations, err := s.Subscriptions.RevocationsBySubscription(ctx, sub.ID)
	check(t, err)
	if len(revocations) != 1 || revocations[0].TransactionID != revocation.TransactionID || !revocations[0].RevokedAt.Equal(revocation.RevokedAt) {
		t.Fatalf("订阅撤销事实：%+v", revocations)
	}

	for _, x := range []struct {
		id, event string
		at        time.Time
	}{{"n2", "e2", base.Add(time.Minute)}, {"n1", "e1", base}} {
		n := &domain.ChannelNotification{ID: id(), Channel: "apple", Status: domain.NotificationUnclaimed, ReceivedAt: base,
			Notification: domain.Notification{NotificationID: x.id, Type: "REFUND", OriginalTransactionID: sub.ChannelRef,
				StoreEvent: &domain.StoreEvent{Kind: "REFUND", NotificationID: x.event, ObservedAt: x.at}}}
		inserted, err := s.Notifications.InsertNotification(ctx, n)
		check(t, err)
		if !inserted {
			t.Fatal("插入待认领通知")
		}
	}
	pending := &domain.ChannelNotification{ID: id(), Channel: "apple", Status: domain.NotificationPending, ReceivedAt: base,
		Notification: domain.Notification{NotificationID: "n0", Type: "SUBSCRIBED", OriginalTransactionID: sub.ChannelRef,
			StoreEvent: &domain.StoreEvent{Kind: "SUBSCRIBED", NotificationID: "e0", ObservedAt: base.Add(-time.Minute)}}}
	inserted, err := s.Notifications.InsertNotification(ctx, pending)
	check(t, err)
	if !inserted {
		t.Fatal("插入 pending 通知")
	}
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		ns, err := s.Notifications.LockClaimable(ctx, "apple", sub.ChannelRef)
		if err != nil {
			return err
		}
		if len(ns) != 3 || ns[0].Notification.NotificationID != "n0" || ns[1].Notification.NotificationID != "n1" || ns[2].Notification.NotificationID != "n2" {
			t.Fatalf("待认领通知顺序：%+v", ns)
		}
		return nil
	}))

	a := &domain.Allowance{ID: id(), UserID: user, Key: "credits", Amount: 100, Per: "P1M", SourceType: domain.SourceSubscription,
		SourceID: sub.ID, AnchorAt: base, NextAt: base, EndsAt: base.AddDate(0, 1, 0)}
	check(t, s.Quota.CreateAllowance(ctx, a))
	b := &domain.Bucket{ID: id(), UserID: user, Key: "credits", Kind: domain.BucketPeriod, SourceType: domain.SourceAllowance,
		SourceID: a.ID, PeriodStart: ptr(base), Granted: 100, Remaining: 80, StartsAt: base, ExpiresAt: ptr(base.AddDate(0, 1, 0))}
	inserted, err = s.Quota.InsertBucket(ctx, b)
	check(t, err)
	if !inserted {
		t.Fatal("插入订阅桶")
	}
	refundID := id()
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		b.RevokedAt, b.RefundID = ptr(base.Add(time.Hour)), refundID
		if err := s.Quota.SaveSubscriptionBucket(ctx, b); err != nil {
			return err
		}
		bs, err := s.Quota.BucketsByRefund(ctx, refundID)
		if err != nil {
			return err
		}
		if len(bs) != 1 || bs[0].ID != b.ID || bs[0].RevokedAt == nil {
			t.Fatalf("退款桶：%+v", bs)
		}
		return nil
	}))
}
