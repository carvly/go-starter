package app

import (
	"testing"

	"app.local/internal/kit/uow/uowtest"
	billingdomain "app.local/internal/modules/billing/domain"
	billingtest "app.local/internal/modules/billing/domain/domaintest"
	"app.local/internal/modules/user"
	userdomain "app.local/internal/modules/user/domain"
	usertest "app.local/internal/modules/user/domain/domaintest"
)

// billing 的 UserDirectory 契约，用真实的 user Service（仓库是内存 fake）跑适配器。
func TestBillingUsers_UserDirectoryContract(t *testing.T) {
	billingtest.RunUserDirectoryContract(t, func(t *testing.T) (billingdomain.UserDirectory, string, string) {
		fakes := usertest.NewFakes()
		deps := fakes.Deps()
		deps.UoW = uowtest.Immediate{}
		deps.Issuer = usertest.Issuer{}
		deps.Config = usertest.TestConfig()
		active, deleted := usertest.ValidUser(), usertest.ValidUser()
		active.Status, deleted.Status = userdomain.UserStatusActive, userdomain.UserStatusDeleted
		for _, u := range []*userdomain.User{active, deleted} {
			if err := fakes.Users.Create(t.Context(), u); err != nil {
				t.Fatal(err)
			}
		}
		return billingUsers{userdomain.NewService(deps)}, active.ID, deleted.ID
	})
}

// 微信支付 JSAPI 查 openid：有就返回，用户没用这个应用登录过时返回空串（billing 据此返回 payer_identity_required）。
func TestBillingUsers_WeChatOpenID(t *testing.T) {
	fakes := usertest.NewFakes()
	deps := fakes.Deps()
	deps.UoW = uowtest.Immediate{}
	deps.Issuer = usertest.Issuer{}
	deps.Config = usertest.TestConfig()
	u := usertest.ValidUser()
	if err := fakes.Users.Create(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	if err := fakes.OpenIDs.Upsert(t.Context(), u.ID, "wxmp", "o-mp"); err != nil {
		t.Fatal(err)
	}
	a := billingUsers{userdomain.NewService(deps)}
	if got, err := a.WeChatOpenID(t.Context(), u.ID, "wxmp"); err != nil || got != "o-mp" {
		t.Fatalf("WeChatOpenID = %q %v", got, err)
	}
	if got, err := a.WeChatOpenID(t.Context(), u.ID, "wxother"); err != nil || got != "" {
		t.Fatalf("没有 openid 时返回空串：%q %v", got, err)
	}
}

// 小程序能力与登录共用 WECHAT_MINI_*：没配小程序时为 nil（启用小程序虚拟支付会拒绝启动），配了时 AppID 与登录一致。
func TestBillingWeChatMini(t *testing.T) {
	if billingWeChatMini(user.WeChatAppCredentials{}, nil) != nil {
		t.Fatal("没配小程序时为 nil")
	}
	m := billingWeChatMini(user.WeChatAppCredentials{AppID: "wxmini", Secret: "s"}, nil)
	if m == nil || m.AppID() != "wxmini" {
		t.Fatalf("与登录同一个小程序：%v", m)
	}
}
