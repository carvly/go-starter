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

// trial 保存一份启用的免费试用设置。
func (e *pgEnv) trial(t *testing.T, level int, duration string, rules ...string) *domain.Trial {
	t.Helper()
	tr, err := e.svc.GetTrial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	tr.Enabled, tr.Level, tr.Duration, tr.Conditions = true, level, duration, domain.Conditions{Rules: rules}
	if err := e.svc.SaveTrial(t.Context(), tr); err != nil {
		t.Fatal(err)
	}
	return tr
}

// trialAwards 是用户的试用授予（级别、时长）。
func (e *pgEnv) trialAwards(t *testing.T, user string) []domain.Award {
	t.Helper()
	rows, err := e.h.Resolve(t.Context()).Query(t.Context(), `SELECT level, duration FROM awards WHERE source = 'trial' AND user_id = $1`, user)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []domain.Award
	for rows.Next() {
		var a domain.Award
		if err := rows.Scan(&a.Level, &a.Duration); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

// 并发领取试用：每人只成功一次。
func TestService_ConcurrentTrialOnce(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	e.trial(t, 2, "P7D")
	user := uuid.NewV7().String()
	errs := parallel(6, func(int) error {
		_, err := e.svc.StartTrial(ctx, user, web)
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
	if ok != 1 || e.count(t, "membership_segments", user) != 1 {
		t.Fatalf("成功 %d 次，时段 %d 段", ok, e.count(t, "membership_segments", user))
	}
}

// 试用是全项目一份设置：几个员工基于同一版本并发保存，只有一个成功，其余提示已被修改。
func TestService_ConcurrentTrialEnableOnce(t *testing.T) {
	e := newPGService(t)
	errs := parallel(4, func(int) error {
		return e.svc.SaveTrial(t.Context(), &domain.Trial{Enabled: true, Level: 2, Duration: "P3D"})
	})
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, domain.ErrTrialConflict):
			t.Fatalf("%v", err)
		}
	}
	tr, err := e.svc.GetTrial(t.Context())
	if ok != 1 || err != nil || tr.Version != 1 || !tr.Enabled {
		t.Fatalf("保存成功 %d 次，设置 %+v %v", ok, tr, err)
	}
}

// 领取的判断与支付入账并发：同一用户的会员卡入账先持有用户锁；领取等到锁后重查“有没有会员、有没有订阅”，已经有会员，
// 不再发放。
func TestService_TrialRechecksTierUnderUserLock(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	e.trial(t, 2, "P7D")
	user := uuid.NewV7().String()
	o := e.order(t, user, e.sell(t, proCard(), 5800), 1)

	locked, trialDone, held := make(chan struct{}), make(chan error, 1), make(chan error, 1)
	go func() {
		held <- e.h.Run(ctx, func(ctx context.Context) error {
			if err := postgres.NewMembershipRepository(e.h).LockUser(ctx, user); err != nil {
				return err
			}
			close(locked)
			time.Sleep(500 * time.Millisecond) // 让领取停在用户锁上
			return e.svc.ConfirmPayment(ctx, "wechatpay", o.ID, domain.PaymentResult{ChannelTxnID: "t-" + o.ID, AmountCents: o.AmountCents, Currency: o.Currency, PaidAt: time.Now()})
		})
	}()
	<-locked
	go func() {
		_, err := e.svc.StartTrial(ctx, user, web)
		trialDone <- err
	}()
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	if err := <-trialDone; !errors.Is(err, domain.ErrTrialUnavailable) {
		t.Fatalf("已经有会员，不能再领试用：%v", err)
	}
}

// 领取进行中（已经锁住试用）时修改或停用试用：修改等领取提交后才执行，这笔授予按领取时读到的内容，修改之后的领取按新内容。
func TestService_TrialUpdateWaitsForClaim(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(tr *domain.Trial)
	}{
		{"停用", func(tr *domain.Trial) { tr.Enabled = false }},
		{"换级别和时长", func(tr *domain.Trial) { tr.Level, tr.Duration = 3, "P1D" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			inside, release := make(chan struct{}, 1), make(chan struct{})
			// 失败时也放行领取：否则它的事务一直不提交，测试清理时关库会卡住。
			unblock := sync.OnceFunc(func() { close(release) })
			t.Cleanup(unblock)
			// 领取在事务里锁住试用之后查"领过没有"：让它停在那里，保持持锁的状态。
			e := newPGService(t, func(d *domain.Deps) { d.Awards = gatedAwards{d.Awards, inside, release} })
			ctx := t.Context()
			tr := e.trial(t, 2, "P3D")
			user := uuid.NewV7().String()

			claimed := make(chan error, 1)
			go func() {
				_, err := e.svc.StartTrial(ctx, user, web)
				claimed <- err
			}()
			<-inside
			updated := make(chan error, 1)
			go func() {
				change := *tr
				c.change(&change)
				updated <- e.svc.SaveTrial(ctx, &change)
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
			if got := e.trialAwards(t, user); len(got) != 1 || got[0].Level != 2 || got[0].Duration != "P3D" {
				t.Fatalf("按领取时读到的内容发放：%+v", got)
			}
		})
	}
}

// 修改先提交、领取后锁住试用：停用后领取失败；换了内容的按新内容发放，不会出现级别和时长一新一旧。
func TestService_TrialClaimAfterUpdateUsesNewContent(t *testing.T) {
	for _, c := range []struct {
		name    string
		change  func(tr *domain.Trial)
		wantErr error
	}{
		{"停用", func(tr *domain.Trial) { tr.Enabled = false }, domain.ErrTrialUnavailable},
		{"换级别和时长", func(tr *domain.Trial) { tr.Level, tr.Duration = 3, "P1D" }, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newPGService(t)
			ctx := t.Context()
			tr := e.trial(t, 2, "P3D")
			user := uuid.NewV7().String()

			// 修改的事务改好试用后先不提交（持有行锁），领取锁住用户后停在试用的共享锁上，等修改提交后按新的行判断。
			changed, claimDone, held := make(chan struct{}), make(chan error, 1), make(chan error, 1)
			go func() {
				held <- e.h.Run(ctx, func(ctx context.Context) error {
					change := *tr
					c.change(&change)
					if err := e.svc.SaveTrial(ctx, &change); err != nil {
						return err
					}
					close(changed)
					time.Sleep(300 * time.Millisecond) // 让领取停在试用的行锁上
					return nil
				})
			}()
			<-changed
			go func() {
				_, err := e.svc.StartTrial(ctx, user, web)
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
			if c.wantErr == nil && (len(got) != 1 || got[0].Level != 3 || got[0].Duration != "P1D") {
				t.Fatalf("按修改后的内容发放：%+v", got)
			}
			if c.wantErr != nil && len(got) != 0 {
				t.Fatalf("停用后不发放：%+v", got)
			}
		})
	}
}

// 领取人数含已收回的（与每人一次同口径）。
func TestService_TrialClaimsCountRevoked(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	e.trial(t, 2, "P3D")
	a, err := e.svc.StartTrial(ctx, uuid.NewV7().String(), web)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.StartTrial(ctx, uuid.NewV7().String(), web); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RevokeAward(ctx, a.ID, uuid.NewV7().String(), "误领"); err != nil {
		t.Fatal(err)
	}
	claims, err := e.svc.TrialClaims(ctx)
	if err != nil || claims != 2 {
		t.Fatalf("领取人数：%v %v", claims, err)
	}
}

// gatedAwards 在事务里查"领过没有"时先通知 inside，等 release 关闭再继续。
type gatedAwards struct {
	domain.AwardRepository
	inside  chan<- struct{}
	release <-chan struct{}
}

func (g gatedAwards) TrialClaimed(ctx context.Context, userID string) (bool, error) {
	if uow.InTransaction(ctx) {
		g.inside <- struct{}{}
		<-g.release
	}
	return g.AwardRepository.TrialClaimed(ctx, userID)
}
