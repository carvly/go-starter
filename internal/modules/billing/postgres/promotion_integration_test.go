//go:build integration

package postgres_test

import (
	"errors"
	"testing"
	"uuid"

	"app.local/internal/modules/billing/domain"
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
