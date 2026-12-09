//go:build integration

package postgres_test

import (
	"errors"
	"testing"
	"uuid"

	"app.local/internal/modules/billing/domain"
)

var web = domain.ClientContext{Platform: "web"}

// 同一个码并发兑换：只有一个成功，只有一份授予。
func TestService_ConcurrentRedeemOnce(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	l := e.sell(t, proCard(), 5800)
	_, codes, err := e.svc.CreateRedeemBatch(ctx, domain.RedeemBatchInput{Name: "卡密", Purpose: domain.RedeemDistribution, ProductID: l.ProductID, CodeCount: 1})
	if err != nil {
		t.Fatal(err)
	}
	const n = 8
	errs := parallel(n, func(int) error {
		_, err := e.svc.Redeem(ctx, uuid.NewV7().String(), codes[0], web)
		return err
	})
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, domain.ErrRedeemCodeInvalid):
			t.Fatalf("其余按无效处理：%v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("成功 %d 次", ok)
	}
	var awards int
	if err := e.h.Resolve(ctx).QueryRow(ctx, `SELECT count(*) FROM awards WHERE source = 'redeem'`).Scan(&awards); err != nil || awards != 1 {
		t.Fatalf("授予 %d 条：%v", awards, err)
	}
}

// 每人限一个的批次：同一用户兑换第二个码失败时整个事务回滚，这个码仍然可以给别人用。
func TestService_RedeemLimitRollsBack(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	l := e.sell(t, proCard(), 5800)
	_, codes, err := e.svc.CreateRedeemBatch(ctx, domain.RedeemBatchInput{Name: "活动", Purpose: domain.RedeemCampaign, ProductID: l.ProductID, CodeCount: 2, OncePerUser: true})
	if err != nil {
		t.Fatal(err)
	}
	user := uuid.NewV7().String()
	if _, err := e.svc.Redeem(ctx, user, codes[0], web); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Redeem(ctx, user, codes[1], web); !errors.Is(err, domain.ErrRedeemLimitReached) {
		t.Fatalf("第二个码：%v", err)
	}
	if _, err := e.svc.Redeem(ctx, uuid.NewV7().String(), codes[1], web); err != nil {
		t.Fatalf("回滚后码仍然可用：%v", err)
	}
}
