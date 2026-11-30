//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/postgres"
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

// 并发开通同一档位组的试用：只成功一次。
func TestService_ConcurrentTrialOnce(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	p := proCard()
	p.Trial = &domain.Trial{Duration: "P7D"}
	e.sell(t, p, 5800)
	user := uuid.NewV7().String()
	errs := parallel(6, func(int) error {
		_, err := e.svc.StartTrial(ctx, user, p.Code, web)
		return err
	})
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, domain.ErrTrialUsed) && !errors.Is(err, domain.ErrTrialUnavailable):
			t.Fatalf("%v", err)
		}
	}
	if ok != 1 || e.count(t, "entitlement_segments", user) != 1 {
		t.Fatalf("成功 %d 次，时段 %d 段", ok, e.count(t, "entitlement_segments", user))
	}
}

// 试用的档位检查与支付入账并发：试用在锁外检查通过之后，同一用户的 Max 入账先提交；试用拿到用户锁后按最新的档位再查，
// 不再发放。
func TestService_TrialRechecksTierUnderUserLock(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	p := proCard()
	p.Trial = &domain.Trial{Duration: "P7D"}
	e.sell(t, p, 5800)
	maxCard := domain.Product{Code: "plan_max_card", Kind: domain.ProductNonRenewing, Title: "Max 月卡", Period: "P1M",
		Grants: []domain.Grant{{Type: domain.GrantTier, Group: "plan", Level: 3}}}
	user := uuid.NewV7().String()
	o := e.order(t, user, e.sell(t, maxCard, 9800), 1)

	locked, trialDone := make(chan struct{}), make(chan error, 1)
	held := make(chan error, 1)
	go func() {
		held <- e.h.Run(ctx, func(ctx context.Context) error {
			if err := postgres.NewEntitlementRepository(e.h).LockUser(ctx, user); err != nil {
				return err
			}
			close(locked)
			time.Sleep(500 * time.Millisecond) // 让试用做完锁外的检查，停在用户锁上
			return e.svc.ConfirmPayment(ctx, "wechatpay", o.ID, domain.PaymentResult{ChannelTxnID: "t-" + o.ID, AmountCents: o.AmountCents, Currency: o.Currency, PaidAt: time.Now()})
		})
	}()
	<-locked
	go func() {
		_, err := e.svc.StartTrial(ctx, user, p.Code, web)
		trialDone <- err
	}()
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	if err := <-trialDone; !errors.Is(err, domain.ErrTrialUnavailable) {
		t.Fatalf("Max 已生效，不能再试用 Pro：%v", err)
	}
}
