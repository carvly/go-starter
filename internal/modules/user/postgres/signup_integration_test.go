//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"

	"uuid"

	"app.local/internal/modules/user"
	"app.local/internal/modules/user/domain"
	"app.local/internal/modules/user/domain/domaintest"
	"app.local/internal/modules/user/postgres"
	"app.local/internal/platform/dbtx"
	"app.local/internal/platform/migrate"
	"app.local/internal/platform/postgres/pgtest"
)

// 升级前已有的账号由迁移回填为 direct；之后建号时由代码显式写入，不依赖列默认值（契约测试里 ValidUser 的来源不是
// direct，读回相同的值）。
func TestMigration_SignupSourceBackfillsDirect(t *testing.T) {
	pool := pgtest.Pool(t, user.Migrations)
	ctx := t.Context()
	runner, err := migrate.NewRunner(pool.Config().ConnString(), []migrate.Source{user.Migrations})
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Down("user"); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewV7().String()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, display_name, last_login_at, signup_client) VALUES ($1, 'u', now(), 'web')`, id); err != nil {
		t.Fatal(err)
	}
	if err := runner.Up(); err != nil {
		t.Fatal(err)
	}
	var source string
	if err := pool.QueryRow(ctx, `SELECT signup_source FROM users WHERE id = $1`, id).Scan(&source); err != nil {
		t.Fatal(err)
	}
	if source != domain.SignupSourceDirect {
		t.Errorf("升级前的账号 signup_source = %q, want direct", source)
	}
}

// raceIdentities 在指定的时刻插入"另一个请求"，构造确定的并发交错：beforeCreate 在建登录方式之前、afterGet 在第一次
// 按身份查询之后各执行一次。
type raceIdentities struct {
	domain.IdentityRepository
	beforeCreate func()
	afterGet     func()
}

func (r *raceIdentities) Create(ctx context.Context, v *domain.Identity) error {
	if f := r.beforeCreate; f != nil {
		r.beforeCreate = nil
		f()
	}
	return r.IdentityRepository.Create(ctx, v)
}

func (r *raceIdentities) GetByProviderSubject(ctx context.Context, provider, subject string) (*domain.Identity, error) {
	idn, err := r.IdentityRepository.GetByProviderSubject(ctx, provider, subject)
	if f := r.afterGet; f != nil {
		r.afterGet = nil
		f()
	}
	return idn, err
}

func newRaceService(handle *dbtx.Handle, policy domain.SessionPolicy, identities domain.IdentityRepository) *domain.Service {
	cfg := domaintest.TestConfig()
	return domain.NewService(domain.Deps{
		Users:         postgres.NewRepository(handle),
		Identities:    identities,
		OpenIDs:       postgres.NewWeChatOpenIDRepository(handle),
		Sessions:      postgres.NewSessionRepository(handle, cfg.SessionIdleTimeout),
		States:        postgres.NewOAuthStateRepository(handle),
		Codes:         postgres.NewVerificationCodeRepository(handle),
		Counters:      postgres.NewVerificationCounterRepository(handle),
		Publisher:     &domaintest.Publisher{},
		UoW:           handle,
		Config:        cfg,
		SessionPolicy: policy,
	})
}

// assertOneAccount 检查同一身份的两次并发首次登录：只有一个账号，两次都成功并落在它上面，恰好一次 AccountCreated。
func assertOneAccount(t *testing.T, handle *dbtx.Handle, first, second *domain.IssuedSession) {
	t.Helper()
	if !first.AccountCreated || second.AccountCreated {
		t.Errorf("AccountCreated = %v / %v, want 先提交的 true、后到的 false", first.AccountCreated, second.AccountCreated)
	}
	if first.Session.UserID != second.Session.UserID {
		t.Errorf("两次登录落在不同账号：%s / %s", first.Session.UserID, second.Session.UserID)
	}
	var users, sessions int
	if err := handle.Resolve(context.Background()).QueryRow(context.Background(),
		`SELECT (SELECT count(*) FROM users), (SELECT count(*) FROM user_sessions)`).Scan(&users, &sessions); err != nil {
		t.Fatal(err)
	}
	if users != 1 || sessions != 2 {
		t.Errorf("users = %d, sessions = %d, want 1 个账号、2 个会话", users, sessions)
	}
}

// 两个请求都没查到身份、都去建号：后到的在 (provider, subject) 唯一约束上失败，整体重跑后按已有账号登录。
// 有没有会话策略各测一次（有策略时重跑还要重新准备策略）。
func TestLogin_ConcurrentFirstLoginUniqueConflictRetries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		policy domain.SessionPolicy
	}{{"没有会话策略", nil}, {"登记了会话策略", domain.NewSlotLimit(5)}} {
		t.Run(tc.name, func(t *testing.T) {
			handle := pgtest.Handle(t, user.Migrations)
			ext := domain.ExternalIdentity{Provider: domain.ProviderWeChat, Subject: "race-unique", WeChatAppID: "app-appid", WeChatOpenID: "openid-race-unique"}
			lc := domain.LoginClient{Client: domain.ClientAndroid, DeviceClass: domain.DeviceClassPhone, IP: "127.0.0.1"}
			other := newRaceService(handle, tc.policy, postgres.NewIdentityRepository(handle))
			var first *domain.IssuedSession
			identities := &raceIdentities{IdentityRepository: postgres.NewIdentityRepository(handle)}
			identities.beforeCreate = func() {
				// 这个请求已经查过身份、建了用户行（未提交）；另一个请求在独立事务里先完成首次登录并提交。
				var err error
				if first, err = other.Login(context.Background(), lc, ext); err != nil {
					t.Fatal(err)
				}
			}
			second, err := newRaceService(handle, tc.policy, identities).Login(t.Context(), lc, ext)
			if err != nil {
				t.Fatalf("后到的登录失败：%v", err)
			}
			assertOneAccount(t, handle, first, second)
		})
	}
}

// 准备会话策略时还查不到身份，进事务时先到的请求已经提交：准备的账号对不上，整体重跑后按已有账号登录。
func TestLogin_ConcurrentFirstLoginPolicyPrepareStaleRetries(t *testing.T) {
	handle := pgtest.Handle(t, user.Migrations)
	policy := domain.NewSlotLimit(5)
	ext := domain.ExternalIdentity{Provider: domain.ProviderWeChat, Subject: "race-prepare", WeChatAppID: "app-appid", WeChatOpenID: "openid-race-prepare"}
	lc := domain.LoginClient{Client: domain.ClientAndroid, DeviceClass: domain.DeviceClassPhone, IP: "127.0.0.1"}
	other := newRaceService(handle, policy, postgres.NewIdentityRepository(handle))
	var first *domain.IssuedSession
	identities := &raceIdentities{IdentityRepository: postgres.NewIdentityRepository(handle)}
	identities.afterGet = func() {
		// 这个请求准备策略时没查到身份；另一个请求随即完成首次登录并提交。
		var err error
		if first, err = other.Login(context.Background(), lc, ext); err != nil {
			t.Fatal(err)
		}
	}
	second, err := newRaceService(handle, policy, identities).Login(t.Context(), lc, ext)
	if err != nil {
		t.Fatalf("后到的登录失败：%v", err)
	}
	assertOneAccount(t, handle, first, second)
}

// 绑定同理：查不到这个身份之后、建登录方式之前，别的请求用它首次登录建了号。绑定在唯一约束上失败，返回"已绑定其它账号"，
// 不是 500。
func TestBind_ConcurrentFirstLoginTakesIdentity(t *testing.T) {
	handle := pgtest.Handle(t, user.Migrations)
	lc := domain.LoginClient{Client: domain.ClientWeb, IP: "127.0.0.1"}
	plain := newRaceService(handle, nil, postgres.NewIdentityRepository(handle))
	owner, err := plain.Login(t.Context(), lc, domain.ExternalIdentity{Provider: domain.ProviderWeChat, Subject: "bind-owner"})
	if err != nil {
		t.Fatal(err)
	}
	phone := domain.ExternalIdentity{Provider: domain.ProviderPhone, Subject: "+8613800000099", AMR: domain.AMROTPSMS}
	identities := &raceIdentities{IdentityRepository: postgres.NewIdentityRepository(handle)}
	identities.beforeCreate = func() {
		if _, err := plain.Login(context.Background(), lc, phone); err != nil {
			t.Fatal(err)
		}
	}
	_, err = newRaceService(handle, nil, identities).BindIdentity(t.Context(), owner.Session.ID, phone)
	if !errors.Is(err, domain.ErrAlreadyBound) {
		t.Errorf("BindIdentity error = %v, want ErrAlreadyBound", err)
	}
}
