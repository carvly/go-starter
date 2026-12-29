package domain_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"app.local/internal/kit/page"
	"app.local/internal/kit/uow/uowtest"
	"app.local/internal/modules/user/domain"
	"app.local/internal/modules/user/domain/domaintest"
)

func newAccountService() (*domain.Service, *domaintest.Fakes) {
	fakes := domaintest.NewFakes()
	deps := fakes.Deps()
	deps.UoW = uowtest.Immediate{}
	deps.Config = domaintest.TestConfig()
	return domain.NewService(deps), fakes
}

func wechatIdentity(subject string) domain.ExternalIdentity {
	return domain.ExternalIdentity{
		Provider:     domain.ProviderWeChat,
		Subject:      subject,
		Name:         "微信昵称",
		AvatarURL:    "https://example.com/a.png",
		WeChatAppID:  "mini-appid",
		WeChatOpenID: "openid-" + subject,
	}
}

func TestResolveLogin_NewIdentityCreatesUser(t *testing.T) {
	svc, fakes := newAccountService()
	tokens, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, DeviceName: "dev", IP: "127.0.0.1", UserAgent: "test-agent"}, wechatIdentity("u1"))
	if err != nil {
		t.Fatal(err)
	}
	if tokens.Token == "" {
		t.Fatalf("tokens = %+v", tokens)
	}
	user, err := fakes.Users.GetByID(t.Context(), tokens.Session.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if user.DisplayName != "微信昵称" || user.Status != domain.UserStatusActive {
		t.Errorf("user = %+v", user)
	}
	if user.SignupClient != domain.ClientWeChatMiniprogram || user.LastLoginAt.IsZero() {
		t.Errorf("注册客户端或最近登录时间未写入：%+v", user)
	}
	idns, err := fakes.Identities.ListByUser(t.Context(), user.ID)
	if err != nil || len(idns) != 1 || idns[0].Subject != "u1" {
		t.Fatalf("identities = %v, %v", idns, err)
	}
	if got := fakes.OpenIDs.OpenIDs(user.ID); got["mini-appid"] != "openid-u1" {
		t.Errorf("openids = %v", got)
	}
	if tokens.Session.LoginIdentityID == nil || *tokens.Session.LoginIdentityID != idns[0].ID {
		t.Errorf("login_identity_id = %v, want %v", tokens.Session.LoginIdentityID, idns[0].ID)
	}
	if len(tokens.Session.AMR) != 1 || tokens.Session.AMR[0] != "wechat" {
		t.Errorf("amr = %v", tokens.Session.AMR)
	}
}

func TestResolveLogin_FallbackNickname(t *testing.T) {
	svc, fakes := newAccountService()
	ext := wechatIdentity("u-empty")
	ext.Name = "   " // 空白昵称回退兜底值
	if _, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, IP: "127.0.0.1"}, ext); err != nil {
		t.Fatal(err)
	}
	users := fakes.Users.UsersList()
	if len(users) != 1 {
		t.Fatalf("用户数 = %d, want 1", len(users))
	}
	user, err := fakes.Users.GetByID(t.Context(), users[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !defaultNamePattern.MatchString(user.DisplayName) {
		t.Errorf("display_name = %q, want 用户·XXXX", user.DisplayName)
	}
}

func TestResolveLogin_LongNicknameTruncated(t *testing.T) {
	svc, fakes := newAccountService()
	ext := wechatIdentity("u-long")
	ext.Name = strings.Repeat("长", 100)
	if _, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, IP: "127.0.0.1"}, ext); err != nil {
		t.Fatal(err)
	}
	for _, user := range fakes.Users.UsersList() {
		if n := len([]rune(user.DisplayName)); n != 64 {
			t.Errorf("昵称长度 = %d, want 64", n)
		}
	}
}

func TestResolveLogin_ExistingIdentitySameAccount(t *testing.T) {
	svc, fakes := newAccountService()
	first, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, IP: "127.0.0.1"}, wechatIdentity("u2"))
	if err != nil {
		t.Fatal(err)
	}
	// 同一 unionid 从另一个入口进来：不建号，更新 openid。
	ext := wechatIdentity("u2")
	ext.WeChatAppID, ext.WeChatOpenID = "app-appid", "openid-app-u2"
	second, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientAndroid, IP: "127.0.0.1"}, ext)
	if err != nil {
		t.Fatal(err)
	}
	if second.Session.UserID != first.Session.UserID {
		t.Errorf("两次登录的账号不同：%v vs %v", first.Session.UserID, second.Session.UserID)
	}
	if got := fakes.OpenIDs.OpenIDs(first.Session.UserID); got["app-appid"] != "openid-app-u2" || got["mini-appid"] != "openid-u2" {
		t.Errorf("openids = %v, want 两个入口都在", got)
	}
	if n := len(fakes.Users.UsersList()); n != 1 {
		t.Errorf("用户数 = %d, want 1", n)
	}
}

func TestResolveLogin_DisabledAccountRejected(t *testing.T) {
	svc, _ := newAccountService()
	tokens, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, IP: "127.0.0.1"}, wechatIdentity("u3"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Disable(t.Context(), tokens.Session.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, IP: "127.0.0.1"}, wechatIdentity("u3")); !errors.Is(err, domain.ErrAccountUnavailable) {
		t.Errorf("停用后登录 error = %v, want ErrAccountUnavailable", err)
	}
	// 换个入口也不行了。
	ext := wechatIdentity("u3")
	ext.WeChatAppID = "web-appid"
	if _, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeb, IP: "127.0.0.1"}, ext); !errors.Is(err, domain.ErrAccountUnavailable) {
		t.Errorf("停用后换入口登录 error = %v, want ErrAccountUnavailable", err)
	}
}

func TestResolveBind_Branches(t *testing.T) {
	// 当前会话属于 A。
	svcA, fakesA := newAccountService()
	tokensA, err := svcA.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, IP: "127.0.0.1"}, wechatIdentity("bind-a"))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("换成另一个 unionid：替换、吊销旧会话、当前会话改指向、旧 openid 清空", func(t *testing.T) {
		// A 的另一个会话（用旧微信登录）。
		other, err := svcA.Login(t.Context(), domain.LoginClient{Client: domain.ClientAndroid, IP: "127.0.0.1"}, wechatIdentity("bind-a"))
		if err != nil {
			t.Fatal(err)
		}
		bound, err := svcA.BindIdentity(t.Context(), tokensA.Session.ID, wechatIdentity("bind-a2"))
		if err != nil {
			t.Fatal(err)
		}
		idns, _ := fakesA.Identities.ListByUser(t.Context(), tokensA.Session.UserID)
		if len(idns) != 1 || idns[0].ID != bound.ID || idns[0].Subject != "bind-a2" {
			t.Fatalf("identities = %+v", idns)
		}
		if _, err := fakesA.Sessions.GetValid(t.Context(), other.Session.ID); !errors.Is(err, domain.ErrSessionNotFound) {
			t.Errorf("旧会话未被吊销：%v", err)
		}
		if _, err := fakesA.Sessions.GetValid(t.Context(), tokensA.Session.ID); err != nil {
			t.Errorf("当前会话不应被吊销：%v", err)
		}
		cur, err := fakesA.Sessions.Get(t.Context(), tokensA.Session.ID)
		if err != nil || cur.LoginIdentityID == nil || *cur.LoginIdentityID != bound.ID {
			t.Errorf("当前会话的 login_identity_id = %v, want 指向 %v", cur.LoginIdentityID, bound.ID)
		}
		if got := fakesA.OpenIDs.OpenIDs(tokensA.Session.UserID); len(got) != 1 || got["mini-appid"] != "openid-bind-a2" {
			t.Errorf("openids = %v, want 只剩新 unionid 的本入口", got)
		}
	})

	t.Run("绑定已被其它账号占用的 unionid：拒绝", func(t *testing.T) {
		// 同一个 service：账号 B 先登录占住 bind-b，A 再绑它。
		if _, err := svcA.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, IP: "127.0.0.1"}, wechatIdentity("bind-b")); err != nil {
			t.Fatal(err)
		}
		if _, err := svcA.BindIdentity(t.Context(), tokensA.Session.ID, wechatIdentity("bind-b")); !errors.Is(err, domain.ErrAlreadyBound) {
			t.Errorf("绑定别人的 unionid error = %v, want ErrAlreadyBound", err)
		}
	})

	t.Run("重复绑定同一个 unionid：幂等，不换行", func(t *testing.T) {
		svcC, fakesC := newAccountService()
		tokens, err := svcC.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, IP: "127.0.0.1"}, wechatIdentity("bind-c"))
		if err != nil {
			t.Fatal(err)
		}
		first, _ := fakesC.Identities.ListByUser(t.Context(), tokens.Session.UserID)
		if _, err := svcC.BindIdentity(t.Context(), tokens.Session.ID, wechatIdentity("bind-c")); err != nil {
			t.Fatal(err)
		}
		second, _ := fakesC.Identities.ListByUser(t.Context(), tokens.Session.UserID)
		if len(second) != 1 || second[0].ID != first[0].ID {
			t.Errorf("重复绑定换了行：%v -> %v", first, second)
		}
	})
}

func TestReauthenticate(t *testing.T) {
	svc, fakes := newAccountService()
	tokens, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, IP: "127.0.0.1"}, wechatIdentity("re-1"))
	if err != nil {
		t.Fatal(err)
	}

	// 属于当前账号：更新 auth_time、amr 追加。
	if err := svc.Reauthenticate(t.Context(), tokens.Session.ID, wechatIdentity("re-1")); err != nil {
		t.Fatal(err)
	}
	sess, err := fakes.Sessions.Get(t.Context(), tokens.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !sess.AuthTime.After(time.Now().Add(-time.Minute)) || len(sess.AMR) != 2 {
		t.Errorf("auth_time/amr = %v %v", sess.AuthTime, sess.AMR)
	}

	// 别人的 unionid：拒绝。
	if err := svc.Reauthenticate(t.Context(), tokens.Session.ID, wechatIdentity("someone-else")); !errors.Is(err, domain.ErrReauthWrongAccount) {
		t.Errorf("用别人的微信重新验证 error = %v, want ErrReauthWrongAccount", err)
	}
}

func TestUnbindIdentity(t *testing.T) {
	svc, fakes := newAccountService()
	tokens, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, IP: "127.0.0.1"}, wechatIdentity("un-1"))
	if err != nil {
		t.Fatal(err)
	}
	idns, _ := fakes.Identities.ListByUser(t.Context(), tokens.Session.UserID)

	// 唯一的登录方式不能解绑。
	if err := svc.UnbindIdentity(t.Context(), tokens.Session.UserID, idns[0].ID, tokens.Session.ID); !errors.Is(err, domain.ErrLastIdentity) {
		t.Errorf("解绑唯一登录方式 error = %v, want ErrLastIdentity", err)
	}
	if err := svc.UnbindIdentity(t.Context(), tokens.Session.UserID, "no-such", tokens.Session.ID); !errors.Is(err, domain.ErrIdentityNotFound) {
		t.Errorf("解绑不存在 error = %v, want ErrIdentityNotFound", err)
	}
}

func TestDeleteMe(t *testing.T) {
	svc, fakes := newAccountService()
	tokens, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, IP: "127.0.0.1"}, wechatIdentity("del-1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteMe(t.Context(), tokens.Session.UserID, nil); err != nil {
		t.Fatal(err)
	}
	user, err := fakes.Users.GetByID(t.Context(), tokens.Session.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if user.Status != domain.UserStatusDeleted || user.DisplayName != "" || user.AvatarUrl != "" {
		t.Errorf("user = %+v", user)
	}
	if _, err := fakes.Sessions.GetValid(t.Context(), tokens.Session.ID); !errors.Is(err, domain.ErrSessionNotFound) {
		t.Errorf("会话未吊销：%v", err)
	}
	if idns, _ := fakes.Identities.ListByUser(t.Context(), user.ID); len(idns) != 0 {
		t.Errorf("identities = %v, want 空", idns)
	}
	if got := fakes.OpenIDs.OpenIDs(user.ID); len(got) != 0 {
		t.Errorf("openids = %v, want 空", got)
	}
	if n := len(fakes.Publisher.UserDeleted); n != 1 || fakes.Publisher.UserDeleted[0].UserID != user.ID {
		t.Errorf("user_deleted = %v", fakes.Publisher.UserDeleted)
	}

	// 注销后用同一个微信登录是新账号。
	tokens2, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, IP: "127.0.0.1"}, wechatIdentity("del-1"))
	if err != nil {
		t.Fatal(err)
	}
	if tokens2.Session.UserID == user.ID || !tokens2.AccountCreated {
		t.Errorf("注销后同一微信登录应得到新账号、AccountCreated=true：%+v", tokens2)
	}
}

func TestLogout_RevokesByToken(t *testing.T) {
	svc, fakes := newAccountService()
	tokens, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeb, IP: "127.0.0.1"}, wechatIdentity("lo-1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(t.Context(), tokens.Token); err != nil {
		t.Fatalf("登录后的令牌 error = %v", err)
	}
	if err := svc.Logout(t.Context(), tokens.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := fakes.Sessions.GetValid(t.Context(), tokens.Session.ID); !errors.Is(err, domain.ErrSessionNotFound) {
		t.Errorf("登出后会话应失效：%v", err)
	}
	if _, err := svc.Authenticate(t.Context(), tokens.Token); !errors.Is(err, domain.ErrInvalidToken) {
		t.Errorf("登出后的令牌 error = %v, want ErrInvalidToken", err)
	}
	for _, token := range []string{"", "garbage", tokens.Token, strings.Repeat("A", 43)} {
		if err := svc.Logout(t.Context(), token); err != nil {
			t.Errorf("登出 %q 应幂等：%v", token, err)
		}
	}
}

// 库里只有令牌摘要：登录响应里的令牌明文不出现在会话行的任何字段里。
func TestLogin_StoresOnlyTokenHash(t *testing.T) {
	svc, fakes := newAccountService()
	tokens, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeb, IP: "127.0.0.1"}, wechatIdentity("th-1"))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range fakes.Sessions.ListAll() {
		if strings.Contains(fmt.Sprintf("%+v", *v), tokens.Token) {
			t.Fatalf("会话行里出现了令牌明文：%+v", *v)
		}
	}
}

// 空闲超时按 last_used_at 算：持续使用的会话由 touch 续上，一分钟内不重复写；touch 失败不拒绝请求。
func TestAuthenticate_TouchThrottledAndKeepsSessionAlive(t *testing.T) {
	svc, fakes := newAccountService()
	tokens, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeb, IP: "127.0.0.1"}, wechatIdentity("tc-1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(t.Context(), tokens.Token); err != nil {
		t.Fatal(err)
	}
	if fakes.Sessions.Touches != 0 {
		t.Errorf("刚登录（last_used_at 在一分钟内）不应写库，Touch 调用了 %d 次", fakes.Sessions.Touches)
	}

	// 接近空闲超时的会话：鉴权一次后 last_used_at 被续上。
	setLastUsed(t, fakes, tokens.Session.ID, time.Now().Add(-domaintest.TestConfig().SessionIdleTimeout+time.Hour))
	if _, err := svc.Authenticate(t.Context(), tokens.Token); err != nil {
		t.Fatal(err)
	}
	if v, _ := fakes.Sessions.Get(t.Context(), tokens.Session.ID); time.Since(v.LastUsedAt) > time.Minute {
		t.Errorf("touch 后 last_used_at = %v，应接近现在", v.LastUsedAt)
	}

	// 空闲超时的会话失效。
	setLastUsed(t, fakes, tokens.Session.ID, time.Now().Add(-domaintest.TestConfig().SessionIdleTimeout-time.Minute))
	if _, err := svc.Authenticate(t.Context(), tokens.Token); !errors.Is(err, domain.ErrInvalidToken) {
		t.Errorf("空闲超时 error = %v, want ErrInvalidToken", err)
	}

	// touch 失败只影响空闲判断的精度，请求照常成功。
	setLastUsed(t, fakes, tokens.Session.ID, time.Now().Add(-time.Hour))
	fakes.Sessions.TouchErr = errors.New("connection reset")
	if _, err := svc.Authenticate(t.Context(), tokens.Token); err != nil {
		t.Errorf("touch 失败时 Authenticate error = %v, want nil", err)
	}
}

func setLastUsed(t *testing.T, fakes *domaintest.Fakes, sid string, at time.Time) {
	t.Helper()
	v, err := fakes.Sessions.Get(t.Context(), sid)
	if err != nil {
		t.Fatal(err)
	}
	v.LastUsedAt = at
	if err := fakes.Sessions.Create(t.Context(), v); err != nil {
		t.Fatal(err)
	}
}

func TestAuthenticate_MalformedTokenNotQueried(t *testing.T) {
	svc, _ := newAccountService()
	for _, token := range []string{"", "short", strings.Repeat("A", 42), strings.Repeat("A", 44), strings.Repeat("A", 42) + "=", strings.Repeat("A", 42) + "."} {
		if _, err := svc.Authenticate(t.Context(), token); !errors.Is(err, domain.ErrInvalidToken) {
			t.Errorf("Authenticate(%q) error = %v, want ErrInvalidToken", token, err)
		}
	}
}

type guard []domain.DeletionBlocker

func (g guard) DeletionBlockers(context.Context, string) ([]domain.DeletionBlocker, error) {
	return g, nil
}

// 注销前置检查：可以确认的事项要在 acknowledged 里列出，不能确认的一律拒绝；被拒绝时什么也不改。
func TestDeleteMe_Guards(t *testing.T) {
	svc, fakes := newAccountService()
	tokens, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, IP: "127.0.0.1"}, wechatIdentity("del-2"))
	if err != nil {
		t.Fatal(err)
	}
	user := tokens.Session.UserID
	balance := domain.DeletionBlocker{Code: "billing_membership_remaining", Message: "会员时长作废", Acknowledgeable: true}
	svc.AddDeletionGuard(guard{balance})
	bs, err := svc.DeletionBlockers(t.Context(), user)
	if err != nil || len(bs) != 1 || bs[0] != balance {
		t.Fatalf("事项：%+v %v", bs, err)
	}
	if err := svc.DeleteMe(t.Context(), user, nil); !errors.Is(err, domain.ErrDeletionBlocked) {
		t.Fatalf("没确认：%v", err)
	}
	if u, _ := fakes.Users.GetByID(t.Context(), user); u.Status == domain.UserStatusDeleted || len(fakes.Publisher.UserDeleted) != 0 {
		t.Fatal("被拒绝时什么也不改")
	}

	svc.AddDeletionGuard(guard{{Code: "store_subscription", Message: "先取消自动续费"}})
	if err := svc.DeleteMe(t.Context(), user, []string{"billing_membership_remaining", "store_subscription"}); !errors.Is(err, domain.ErrDeletionBlocked) {
		t.Fatalf("不能确认的事项确认了也不行：%v", err)
	}
}

func TestDeleteMe_AcknowledgedProceeds(t *testing.T) {
	svc, fakes := newAccountService()
	tokens, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, IP: "127.0.0.1"}, wechatIdentity("del-3"))
	if err != nil {
		t.Fatal(err)
	}
	svc.AddDeletionGuard(guard{{Code: "billing_membership_remaining", Message: "会员时长作废", Acknowledgeable: true}})
	if err := svc.DeleteMe(t.Context(), tokens.Session.UserID, []string{"billing_membership_remaining"}); err != nil {
		t.Fatal(err)
	}
	if u, _ := fakes.Users.GetByID(t.Context(), tokens.Session.UserID); u.Status != domain.UserStatusDeleted {
		t.Fatalf("确认后注销：%+v", u)
	}
}

// 会话不存在和不属于当前账号对客户端是同一种 404，错误码都是 session_not_found，不能冒出 user_not_found。
func TestKickSession_NotFound(t *testing.T) {
	svc, _ := newAccountService()
	err := svc.KickSession(t.Context(), "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f", "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e60")
	if !errors.Is(err, domain.ErrSessionNotFound) {
		t.Fatalf("KickSession(不存在的会话) error = %v, want ErrSessionNotFound", err)
	}
}

func TestList_QueryIsUserIDOrNickname(t *testing.T) {
	svc, fakes := newAccountService()
	a, b := domaintest.ValidUser(), domaintest.ValidUser()
	b.DisplayName = "x" + a.ID[:8]
	for _, u := range []*domain.User{a, b} {
		if err := fakes.Users.Create(t.Context(), u); err != nil {
			t.Fatal(err)
		}
	}
	p, err := page.New(1, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ q, want string }{
		{"  " + strings.ToUpper(a.ID) + "\t", a.ID},   // 从工单里贴来的 ID：带空白、大写，只按 ID 命中
		{" " + strings.ToUpper(a.ID[:8]) + " ", b.ID}, // 不是 UUID：按昵称包含
	} {
		r, err := svc.List(t.Context(), domain.UserFilter{Keyword: c.q}, domain.DefaultSort, p)
		if err != nil || len(r.Items) != 1 || r.Items[0].ID != c.want {
			t.Fatalf("List(q=%q) = %d 条, %v，期望只有 %s", c.q, len(r.Items), err, c.want)
		}
	}
}
