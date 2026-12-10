//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
	"uuid"

	"app.local/internal/kit/uow"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/postgres"
)

// product 建一个已发布、没有上架项的商品。
func (e *pgEnv) product(t *testing.T, p domain.Product) *domain.Product {
	t.Helper()
	p.Status = domain.ProductActive
	if err := e.svc.CreateProduct(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	return &p
}

func (e *pgEnv) trial(t *testing.T, p *domain.Product, duration string, rules ...string) *domain.Trial {
	t.Helper()
	tr := &domain.Trial{ProductID: p.ID, Duration: duration, Status: domain.TrialActive, Conditions: domain.Conditions{Rules: rules}}
	if err := e.svc.CreateTrial(t.Context(), tr); err != nil {
		t.Fatal(err)
	}
	return tr
}

func maxCardProduct() domain.Product {
	return domain.Product{Code: "plan_max_card", Kind: domain.ProductNonRenewing, Title: "Max 月卡", Period: "P1M",
		Grants: []domain.Grant{{Type: domain.GrantTier, Group: "plan", Level: 3}}}
}

// trialAwards 是用户的试用授予（商品、时长、试用 ID）。
func (e *pgEnv) trialAwards(t *testing.T, user string) []domain.Award {
	t.Helper()
	rows, err := e.h.Resolve(t.Context()).Query(t.Context(),
		`SELECT product_id::text, duration, source_ref FROM awards WHERE source = 'trial' AND user_id = $1`, user)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []domain.Award
	for rows.Next() {
		var a domain.Award
		if err := rows.Scan(&a.ProductID, &a.Duration, &a.SourceRef); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

// 并发领取同一档位组的试用：只成功一次。
func TestService_ConcurrentTrialOnce(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	e.trial(t, e.product(t, proCard()), "P7D")
	user := uuid.NewV7().String()
	errs := parallel(6, func(int) error {
		_, err := e.svc.StartTrial(ctx, user, "plan", web)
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

// 并发启用同一档位组的两份试用：只成功一份。
func TestService_ConcurrentTrialEnableOnce(t *testing.T) {
	e := newPGService(t)
	p := e.product(t, proCard())
	errs := parallel(4, func(int) error {
		return e.svc.CreateTrial(t.Context(), &domain.Trial{ProductID: p.ID, Duration: "P3D", Status: domain.TrialActive})
	})
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, domain.ErrTrialGroupTaken):
			t.Fatalf("%v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("启用了 %d 份", ok)
	}
}

// 领取的档位检查与支付入账并发：同一用户的 Max 入账先持有用户锁；领取等到锁后按最新的档位判断，不再发放。
func TestService_TrialRechecksTierUnderUserLock(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	e.trial(t, e.product(t, proCard()), "P7D")
	user := uuid.NewV7().String()
	o := e.order(t, user, e.sell(t, maxCardProduct(), 9800), 1)

	locked, trialDone, held := make(chan struct{}), make(chan error, 1), make(chan error, 1)
	go func() {
		held <- e.h.Run(ctx, func(ctx context.Context) error {
			if err := postgres.NewEntitlementRepository(e.h).LockUser(ctx, user); err != nil {
				return err
			}
			close(locked)
			time.Sleep(500 * time.Millisecond) // 让领取停在用户锁上
			return e.svc.ConfirmPayment(ctx, "wechatpay", o.ID, domain.PaymentResult{ChannelTxnID: "t-" + o.ID, AmountCents: o.AmountCents, Currency: o.Currency, PaidAt: time.Now()})
		})
	}()
	<-locked
	go func() {
		_, err := e.svc.StartTrial(ctx, user, "plan", web)
		trialDone <- err
	}()
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	if err := <-trialDone; !errors.Is(err, domain.ErrTrialUnavailable) {
		t.Fatalf("Max 已生效，不能再试用 Pro：%v", err)
	}
}

// 领取进行中（已经锁住试用）时修改或停用试用：修改等领取提交后才执行，这笔授予按领取时读到的内容，修改之后的领取按新内容。
func TestService_TrialUpdateWaitsForClaim(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(tr *domain.Trial, maxCard *domain.Product)
	}{
		{"停用", func(tr *domain.Trial, _ *domain.Product) { tr.Status = domain.TrialInactive }},
		{"换商品和时长", func(tr *domain.Trial, maxCard *domain.Product) { tr.ProductID, tr.Duration = maxCard.ID, "P1D" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			inside, release := make(chan struct{}, 1), make(chan struct{})
			// 失败时也放行领取：否则它的事务一直不提交，测试清理时关库会卡住。
			unblock := sync.OnceFunc(func() { close(release) })
			t.Cleanup(unblock)
			// 领取在事务里锁住试用之后查"试用过"：让它停在那里，保持持锁的状态。
			e := newPGService(t, func(d *domain.Deps) { d.Awards = gatedAwards{d.Awards, inside, release} })
			ctx := t.Context()
			pro := e.product(t, proCard())
			maxCard := e.product(t, maxCardProduct())
			tr := e.trial(t, pro, "P3D")
			user := uuid.NewV7().String()

			claimed := make(chan error, 1)
			go func() {
				_, err := e.svc.StartTrial(ctx, user, "plan", web)
				claimed <- err
			}()
			<-inside
			updated := make(chan error, 1)
			go func() {
				change := *tr
				c.change(&change, maxCard)
				updated <- e.svc.UpdateTrial(ctx, &change)
			}()
			select {
			case err := <-updated:
				t.Fatalf("修改要等领取提交：%v", err)
			case <-time.After(300 * time.Millisecond):
			}
			unblock()
			if err := <-claimed; err != nil {
				t.Fatal(err)
			}
			if err := <-updated; err != nil {
				t.Fatal(err)
			}
			if got := e.trialAwards(t, user); len(got) != 1 || got[0].ProductID != pro.ID || got[0].Duration != "P3D" || got[0].SourceRef != tr.ID {
				t.Fatalf("按领取时读到的内容发放：%+v", got)
			}
		})
	}
}

// 修改先提交、领取后锁住试用：停用后领取失败；换了内容的按新内容发放，不会出现商品和时长一新一旧。
func TestService_TrialClaimAfterUpdateUsesNewContent(t *testing.T) {
	for _, c := range []struct {
		name    string
		change  func(tr *domain.Trial, maxCard *domain.Product)
		wantErr error
	}{
		{"停用", func(tr *domain.Trial, _ *domain.Product) { tr.Status = domain.TrialInactive }, domain.ErrTrialUnavailable},
		{"换商品和时长", func(tr *domain.Trial, maxCard *domain.Product) { tr.ProductID, tr.Duration = maxCard.ID, "P1D" }, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newPGService(t)
			ctx := t.Context()
			pro := e.product(t, proCard())
			maxCard := e.product(t, maxCardProduct())
			tr := e.trial(t, pro, "P3D")
			user := uuid.NewV7().String()

			// 修改的事务改好试用后先不提交（持有行锁），领取锁住用户后停在试用的共享锁上，等修改提交后按新的行判断。
			changed, claimDone, held := make(chan struct{}), make(chan error, 1), make(chan error, 1)
			go func() {
				held <- e.h.Run(ctx, func(ctx context.Context) error {
					change := *tr
					c.change(&change, maxCard)
					if err := e.svc.UpdateTrial(ctx, &change); err != nil {
						return err
					}
					close(changed)
					time.Sleep(300 * time.Millisecond) // 让领取停在试用的行锁上
					return nil
				})
			}()
			<-changed
			go func() {
				_, err := e.svc.StartTrial(ctx, user, "plan", web)
				claimDone <- err
			}()
			if err := <-held; err != nil {
				t.Fatal(err)
			}
			err := <-claimDone
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("领取 = %v，want %v", err, c.wantErr)
			}
			got := e.trialAwards(t, user)
			if c.wantErr == nil && (len(got) != 1 || got[0].ProductID != maxCard.ID || got[0].Duration != "P1D") {
				t.Fatalf("按修改后的内容发放：%+v", got)
			}
			if c.wantErr != nil && len(got) != 0 {
				t.Fatalf("停用后不发放：%+v", got)
			}
		})
	}
}

// 领取人数按试用 ID 统计，含已收回的。
func TestService_TrialClaimsCountRevoked(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	tr := e.trial(t, e.product(t, proCard()), "P3D")
	a, err := e.svc.StartTrial(ctx, uuid.NewV7().String(), "plan", web)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.StartTrial(ctx, uuid.NewV7().String(), "plan", web); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RevokeAward(ctx, a.ID, uuid.NewV7().String(), "误领"); err != nil {
		t.Fatal(err)
	}
	claims, err := e.svc.TrialClaims(ctx, []string{tr.ID})
	if err != nil || claims[tr.ID] != 2 {
		t.Fatalf("领取人数：%v %v", claims, err)
	}
}

// gatedAwards 在事务里查"试用过"时先通知 inside，等 release 关闭再继续。
type gatedAwards struct {
	domain.AwardRepository
	inside  chan<- struct{}
	release <-chan struct{}
}

func (g gatedAwards) TrialGroups(ctx context.Context, userID string) ([]string, error) {
	if uow.InTransaction(ctx) {
		g.inside <- struct{}{}
		<-g.release
	}
	return g.AwardRepository.TrialGroups(ctx, userID)
}
