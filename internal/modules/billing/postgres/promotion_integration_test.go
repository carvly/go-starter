//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"uuid"

	"github.com/jackc/pgx/v5/pgconn"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/postgres"
)

func (e *pgEnv) promotion(t *testing.T, p domain.Promotion) *domain.Promotion {
	t.Helper()
	p.Status = domain.PromotionActive
	if err := e.svc.CreatePromotion(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	return &p
}

func countOK(t *testing.T, errs []error, allowed ...error) int {
	t.Helper()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
			continue
		}
		known := false
		for _, a := range allowed {
			known = known || errors.Is(err, a)
		}
		if !known {
			t.Fatalf("意外的错误：%v", err)
		}
	}
	return ok
}

// 总次数 2 的优惠码被 8 个用户并发使用：恰好 2 个下单成功，名额计数等于 2。
func TestService_ConcurrentPromotionTotalLimit(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	l := e.sell(t, proCard(), 5800)
	p := e.promotion(t, domain.Promotion{Name: "限量", Code: "TWO", ProductIDs: []string{l.ProductID}, TotalLimit: 2,
		Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 50}})
	errs := parallel(8, func(int) error {
		_, err := e.svc.CreateOrder(ctx, uuid.NewV7().String(), domain.CreateOrderInput{
			ListingID: l.ID, IdempotencyKey: uuid.NewV7().String(), Client: web, PromotionCode: "two"})
		return err
	})
	if n := countOK(t, errs, domain.ErrPromotionExhausted); n != 2 {
		t.Fatalf("成功 %d 单", n)
	}
	if got, err := e.svc.GetPromotion(ctx, p.ID); err != nil || got.Used != 2 {
		t.Fatalf("名额计数：%+v %v", got, err)
	}
}

// 每人一次的优惠被同一用户并发下单：只有一单用上。
func TestService_ConcurrentPromotionOncePerUser(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	l := e.sell(t, proCard(), 5800)
	e.promotion(t, domain.Promotion{Name: "首单", Code: "FIRST", ProductIDs: []string{l.ProductID}, OncePerUser: true,
		Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 50}})
	user := uuid.NewV7().String()
	errs := parallel(6, func(int) error {
		_, err := e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{
			ListingID: l.ID, IdempotencyKey: uuid.NewV7().String(), Client: web, PromotionCode: "FIRST"})
		return err
	})
	if n := countOK(t, errs, domain.ErrPromotionUsed); n != 1 {
		t.Fatalf("成功 %d 单", n)
	}
	if n := e.count(t, "orders", user); n != 1 {
		t.Fatalf("失败的下单整体回滚，只留下 %d 单", n)
	}
}

// 释放旧订单的"每人一次"优惠与同一用户用新订单预占它交错时不能死锁：预占先锁优惠行、再插入占用记录，释放也必须先锁
// 优惠行。T2 照预占的两步执行（先锁优惠行，停住），T1 释放旧订单，T2 再插入新占用记录。释放先改占用记录、后锁优惠行时，
// T2 等 T1 的占用记录、T1 等 T2 的优惠行，Postgres 判为死锁。
func TestPromotionRepository_ReleaseAndReserveDoNotDeadlock(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	l := e.sell(t, proCard(), 5800)
	p := e.promotion(t, domain.Promotion{Name: "首单", Code: "ONCE", ProductIDs: []string{l.ProductID}, OncePerUser: true,
		Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 50}})
	user := uuid.NewV7().String()
	old, err := e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: uuid.NewV7().String(), Client: web, PromotionCode: "once"})
	if err != nil {
		t.Fatal(err)
	}
	repo := postgres.NewPromotionRepository(e.h)

	locked, proceed := make(chan struct{}), make(chan struct{})
	reserveDone, releaseDone := make(chan error, 1), make(chan error, 1)
	go func() {
		reserveDone <- e.h.Run(ctx, func(ctx context.Context) error {
			q := e.h.Resolve(ctx)
			if _, err := q.Exec(ctx, `UPDATE promotions SET used = used + 1, updated_at = now() WHERE id = $1`, p.ID); err != nil {
				return err
			}
			close(locked)
			<-proceed
			_, err := q.Exec(ctx, `
				INSERT INTO promotion_redemptions (order_id, promotion_id, user_id, once_per_user, status, created_at, updated_at)
				VALUES ($1, $2, $3, true, 'reserved', now(), now())`, uuid.NewV7().String(), p.ID, user)
			return err
		})
	}()
	<-locked
	go func() {
		releaseDone <- e.h.Run(ctx, func(ctx context.Context) error { return repo.ReleaseRedemption(ctx, old.ID) })
	}()
	e.waitLockWait(t, "%promotions%") // 释放停在等优惠行（修复前已经改了占用记录，修复后还没碰）
	close(proceed)
	reserveErr, releaseErr := <-reserveDone, <-releaseDone
	for _, err := range []error{reserveErr, releaseErr} {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "40P01" {
			t.Fatalf("释放与预占死锁：%v", err)
		}
	}
	// 修复后：预占先插入，撞上旧订单仍是 reserved 的占用（每人一次），整个事务回滚；释放随后完成。
	var pgErr *pgconn.PgError
	if !errors.As(reserveErr, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("预占撞上每人一次：%v", reserveErr)
	}
	if releaseErr != nil {
		t.Fatal(releaseErr)
	}
	if used, st := e.promotionUsed(t, p, old.ID); used != 0 || st != "released" {
		t.Fatalf("释放完成：占用 %d，记录 %s", used, st)
	}
}
