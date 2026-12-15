package domain_test

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"app.local/internal/kit/uow/uowtest"
	"app.local/internal/modules/user/domain"
	"app.local/internal/modules/user/domain/domaintest"
)

func TestAddSignupSources_RejectsBadDeclarations(t *testing.T) {
	cases := []struct {
		name   string
		module string
		names  []string
	}{
		{"名字重复", "invite", []string{"invite_link", "invite_link"}},
		{"缺少模块前缀", "invite", []string{"poster_link"}},
		{"只有前缀", "invite", []string{"invite_"}},
		{"格式不合法", "invite", []string{"invite_Link"}},
		{"超过 64 个字符", "invite", []string{"invite_" + strings.Repeat("a", 58)}},
		{"保留的 direct", "direct", []string{"direct"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, _ := newAccountService()
			defer func() {
				if recover() == nil {
					t.Errorf("AddSignupSources(%q, %v) 应该 panic", c.module, c.names)
				}
			}()
			svc.AddSignupSources(c.module, c.names...)
		})
	}

	svc, _ := newAccountService()
	svc.AddSignupSources("invite", "invite_link", "invite_"+strings.Repeat("a", 57))
	svc.AddSignupSources("shop", "shop_invitation")
	defer func() {
		if recover() == nil {
			t.Error("两个模块登记同一个名字应该 panic")
		}
	}()
	svc.AddSignupSources("invite", "invite_link")
}

// 格式合法但没有登记的来源：新账号照常建立并记为 direct，打一条带原值的 warn 日志；已有账号登录不看它、不打日志。
func TestLogin_UnregisteredSignupSourceRecordedAsDirect(t *testing.T) {
	var logs bytes.Buffer
	fakes := domaintest.NewFakes()
	deps := fakes.Deps()
	deps.UoW = uowtest.Immediate{}
	deps.Config = domaintest.TestConfig()
	deps.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	svc := domain.NewService(deps)
	svc.AddSignupSources("invite", "invite_link")

	lc := domain.LoginClient{Client: domain.ClientWeb, SignupSource: "invite_removed"}
	issued, err := svc.Login(t.Context(), lc, wechatIdentity("src-1"))
	if err != nil {
		t.Fatal(err)
	}
	user, err := fakes.Users.GetByID(t.Context(), issued.Session.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if !issued.AccountCreated || user.SignupSource != domain.SignupSourceDirect {
		t.Errorf("AccountCreated = %v, signup_source = %q, want true 和 direct", issued.AccountCreated, user.SignupSource)
	}
	if !strings.Contains(logs.String(), `"level":"WARN"`) || !strings.Contains(logs.String(), `"signup_source":"invite_removed"`) {
		t.Errorf("没有带原值的 warn 日志：%s", logs.String())
	}

	logs.Reset()
	again, err := svc.Login(t.Context(), lc, wechatIdentity("src-1"))
	if err != nil || again.AccountCreated {
		t.Fatalf("已有账号登录 = %+v, %v, want AccountCreated=false", again, err)
	}
	if logs.Len() != 0 {
		t.Errorf("已有账号登录不应因为来源打日志：%s", logs.String())
	}

	// 内置的 direct 是认得的值：显式声明它不算拼错，不打日志。
	issued, err = svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeb, SignupSource: domain.SignupSourceDirect}, wechatIdentity("src-3"))
	if err != nil || !issued.AccountCreated {
		t.Fatalf("声明 direct 的首次登录 = %+v, %v", issued, err)
	}
	if logs.Len() != 0 {
		t.Errorf("声明内置的 direct 不应打日志：%s", logs.String())
	}
}

// 格式不合法的来源在任何写入之前拒绝：不建号，也不写 state。
func TestSignupSourceFormatCheckedBeforeWriting(t *testing.T) {
	svc, fakes := newAccountService()
	if _, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeb, SignupSource: "Bad"}, wechatIdentity("src-2")); !errors.Is(err, domain.ErrSignupSourceInvalid) {
		t.Errorf("Login error = %v, want ErrSignupSourceInvalid", err)
	}
	if n := len(fakes.Users.UsersList()); n != 0 {
		t.Errorf("建了 %d 个账号, want 0", n)
	}
	_, err := svc.StartOAuthFlow(t.Context(), domain.OAuthFlowRequest{
		Provider: "wechat-web", Intent: domain.IntentLogin, WebOrigin: "https://www.example.com", SignupSource: "bad-source", BindingHash: "binding",
	})
	if !errors.Is(err, domain.ErrSignupSourceInvalid) || fakes.States.Len() != 0 {
		t.Errorf("StartOAuthFlow error = %v, states = %d, want ErrSignupSourceInvalid 且没有写 state", err, fakes.States.Len())
	}
}
