//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"
	"uuid"

	"app.local/internal/modules/billing/domain"
)

// waitLockWait 等到有一条语句文本含 pattern（ILIKE）的会话在等行锁：并发测试据此确定性地推进时序，不靠 sleep 碰运气。
func (e *pgEnv) waitLockWait(t *testing.T, pattern string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var n int
		if err := e.h.Resolve(t.Context()).QueryRow(t.Context(), `
			SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query ILIKE $1`, pattern).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("等不到在等锁的语句 %s", pattern)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// promoOrder 建一个带"每人一次"优惠码 ONCE 的待支付订单。
func (e *pgEnv) promoOrder(t *testing.T) (*domain.Order, *domain.Promotion) {
	t.Helper()
	l := e.sell(t, proCard(), 5800)
	p := e.promotion(t, domain.Promotion{Name: "首单", Code: "ONCE", ProductIDs: []string{l.ProductID}, OncePerUser: true,
		Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 50}})
	o, err := e.svc.CreateOrder(t.Context(), uuid.NewV7().String(), domain.CreateOrderInput{
		ListingID: l.ID, IdempotencyKey: uuid.NewV7().String(), Client: web, PromotionCode: "once"})
	if err != nil {
		t.Fatal(err)
	}
	return o, p
}

// promotionUsed 是优惠的占用计数和这笔订单占用记录的状态。
func (e *pgEnv) promotionUsed(t *testing.T, p *domain.Promotion, orderID string) (int64, string) {
	t.Helper()
	got, err := e.svc.GetPromotion(t.Context(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	var status string
	if err := e.h.Resolve(t.Context()).QueryRow(t.Context(), `SELECT status FROM promotion_redemptions WHERE order_id = $1`, orderID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return got.Used, status
}

func (e *pgEnv) status(t *testing.T, o *domain.Order) domain.OrderStatus {
	t.Helper()
	got, err := e.svc.Order(t.Context(), o.UserID, o.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got.Status
}

// 同一订单的两次取消并发：订单关闭一次，优惠只释放一次（占用计数回到 0，不会变成 -1）。
func TestService_ConcurrentCancelReleasesOnce(t *testing.T) {
	e := newPGService(t)
	o, p := e.promoOrder(t)
	errs := parallel(2, func(int) error {
		_, err := e.svc.CancelOrder(t.Context(), o.UserID, o.ID)
		return err
	})
	noErrors(t, errs)
	if used, st := e.promotionUsed(t, p, o.ID); e.status(t, o) != domain.OrderClosed || used != 0 || st != "released" {
		t.Fatalf("状态 %s，占用 %d，记录 %s", e.status(t, o), used, st)
	}
}

// 取消与关单扫描并发（订单已过期）：优惠只释放一次。
func TestService_CancelAndSweepReleaseOnce(t *testing.T) {
	e := newPGService(t)
	o, p := e.promoOrder(t)
	if _, err := e.h.Resolve(t.Context()).Exec(t.Context(), `UPDATE orders SET expires_at = now() - interval '1 minute' WHERE id = $1`, o.ID); err != nil {
		t.Fatal(err)
	}
	errs := parallel(2, func(i int) error {
		if i == 0 {
			_, err := e.svc.CancelOrder(t.Context(), o.UserID, o.ID)
			return err
		}
		_, err := e.svc.CloseExpiredOrders(t.Context())
		return err
	})
	noErrors(t, errs)
	if used, st := e.promotionUsed(t, p, o.ID); e.status(t, o) != domain.OrderClosed || used != 0 || st != "released" {
		t.Fatalf("状态 %s，占用 %d，记录 %s", e.status(t, o), used, st)
	}
}

// 取消与入账交错，先入账：真实的 ConfirmPayment 拿着用户锁和订单行锁、停在核销优惠上（优惠行被另一个事务占着），取消在
// 渠道关单后停在本地关单上；放开后入账先提交，取消的本地关单发现订单已是 paid，什么也不做，优惠按入账核销、不释放。
func TestService_CancelWaitsForConfirm(t *testing.T) {
	e := newPGService(t)
	o, p := e.promoOrder(t)
	locked, release, held := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		held <- e.h.Run(t.Context(), func(ctx context.Context) error {
			if _, err := e.h.Resolve(ctx).Exec(ctx, `SELECT 1 FROM promotions WHERE id = $1 FOR UPDATE`, p.ID); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	confirmed := make(chan error, 1)
	go func() {
		confirmed <- e.svc.ConfirmPayment(t.Context(), "wechatpay", o.ID, domain.PaymentResult{
			ChannelTxnID: "t-first", AmountCents: o.AmountCents, Currency: o.Currency, PaidAt: time.Now()})
	}()
	e.waitLockWait(t, "%FROM promotions%") // 入账停在核销优惠（已拿着订单行锁）
	cancelled := make(chan *domain.Order, 1)
	go func() {
		got, err := e.svc.CancelOrder(t.Context(), o.UserID, o.ID)
		if err != nil {
			t.Error(err)
		}
		cancelled <- got
	}()
	e.waitLockWait(t, "%UPDATE orders SET status%") // 取消停在本地关单
	close(release)
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	if err := <-confirmed; err != nil {
		t.Fatal(err)
	}
	if got := <-cancelled; got == nil || got.Status != domain.OrderPaid {
		t.Fatalf("取消返回入账后的状态：%+v", got)
	}
	if used, st := e.promotionUsed(t, p, o.ID); used != 1 || st != "consumed" {
		t.Fatalf("优惠按入账核销、不释放：占用 %d，记录 %s", used, st)
	}
}

// 取消与入账交错，先关单：取消关单并释放优惠之后渠道才确认到账，照常入账、重新占用名额，订单只有一个最终状态 paid。
func TestService_PaymentAfterCancel(t *testing.T) {
	e := newPGService(t)
	o, p := e.promoOrder(t)
	if got, err := e.svc.CancelOrder(t.Context(), o.UserID, o.ID); err != nil || got.Status != domain.OrderClosed {
		t.Fatalf("取消：%+v %v", got, err)
	}
	if err := e.svc.ConfirmPayment(t.Context(), "wechatpay", o.ID, domain.PaymentResult{ChannelTxnID: "t-late", AmountCents: o.AmountCents, Currency: o.Currency, PaidAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if used, st := e.promotionUsed(t, p, o.ID); e.status(t, o) != domain.OrderPaid || used != 1 || st != "consumed" {
		t.Fatalf("状态 %s，占用 %d，记录 %s", e.status(t, o), used, st)
	}
}
