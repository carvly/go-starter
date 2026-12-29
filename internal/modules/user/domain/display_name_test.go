package domain_test

import (
	"errors"
	"regexp"
	"testing"

	"app.local/internal/modules/user/domain"
	"app.local/internal/modules/user/domain/domaintest"
)

var defaultNamePattern = regexp.MustCompile(`^用户·[0-9A-F]{4}$`)

func signupWithoutName(t *testing.T, svc *domain.Service, fakes *domaintest.Fakes, subject string) *domain.User {
	t.Helper()
	ext := wechatIdentity(subject)
	ext.Name = ""
	tokens, err := svc.Login(t.Context(), domain.LoginClient{Client: domain.ClientWeChatMiniprogram, IP: "127.0.0.1"}, ext)
	if err != nil {
		t.Fatal(err)
	}
	u, err := fakes.Users.GetByID(t.Context(), tokens.Session.UserID)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestSignup_DefaultDisplayNameHasRandomSuffix(t *testing.T) {
	svc, fakes := newAccountService()
	seen := map[string]bool{}
	for i, sub := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		u := signupWithoutName(t, svc, fakes, "u-default-"+sub)
		if !defaultNamePattern.MatchString(u.DisplayName) {
			t.Fatalf("#%d display_name = %q, want 用户·XXXX", i, u.DisplayName)
		}
		seen[u.DisplayName] = true
	}
	if len(seen) < 2 {
		t.Errorf("8 个新账号的默认昵称全部相同：%v", seen)
	}
}

func TestSignup_RegisteredDefaultDisplayName(t *testing.T) {
	svc, fakes := newAccountService()
	svc.SetDefaultDisplayName(func() string { return "  某某用户·0001  " })
	if got := signupWithoutName(t, svc, fakes, "u-custom").DisplayName; got != "某某用户·0001" {
		t.Errorf("display_name = %q, want 某某用户·0001", got)
	}

	blank, blankFakes := newAccountService()
	blank.SetDefaultDisplayName(func() string { return " " })
	if got := signupWithoutName(t, blank, blankFakes, "u-blank").DisplayName; !defaultNamePattern.MatchString(got) {
		t.Errorf("生成函数返回空白时 display_name = %q, want 内置默认昵称", got)
	}
}

func TestSetDefaultDisplayName_PanicsOnNilOrTwice(t *testing.T) {
	for name, register := range map[string]func(*domain.Service){
		"nil": func(s *domain.Service) { s.SetDefaultDisplayName(nil) },
		"twice": func(s *domain.Service) {
			s.SetDefaultDisplayName(domain.SuffixedDisplayName("a"))
			s.SetDefaultDisplayName(domain.SuffixedDisplayName("b"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("want panic")
				}
			}()
			svc, _ := newAccountService()
			register(svc)
		})
	}
}

func TestUpdateMe_BlankDisplayNameRejected(t *testing.T) {
	svc, fakes := newAccountService()
	u := signupWithoutName(t, svc, fakes, "u-blank-update")
	blank := "  \t "
	if _, err := svc.UpdateMe(t.Context(), u.ID, &blank, nil, nil); !errors.Is(err, domain.ErrDisplayNameEmpty) {
		t.Fatalf("UpdateMe(blank) err = %v, want ErrDisplayNameEmpty", err)
	}
	got, err := fakes.Users.GetByID(t.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.DisplayName != u.DisplayName {
		t.Errorf("display_name = %q, want 不变 %q", got.DisplayName, u.DisplayName)
	}
}
