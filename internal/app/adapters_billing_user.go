package app

import (
	"context"
	"errors"

	"app.local/internal/modules/billing"
	"app.local/internal/modules/user"
	userdomain "app.local/internal/modules/user/domain"
	"app.local/internal/platform/httpclient"
	"app.local/internal/platform/oauth"
	"app.local/internal/platform/wechat/miniapp"
)

// billingUsers 用 user 实现 billing 的两个端口：UserDirectory（公开资料，不存在或已注销的用户不算）和
// channel.WeChatOpenIDs（用户在某个微信应用下的 openid，没有时返回空串）。
type billingUsers struct {
	users *userdomain.Service
}

func (a billingUsers) LiveUsers(ctx context.Context, ids []string) (map[string]bool, error) {
	profiles, err := a.users.GetPublicProfiles(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(profiles))
	for id, p := range profiles {
		if p.Status != userdomain.UserStatusDeleted {
			out[id] = true
		}
	}
	return out, nil
}

func (a billingUsers) WeChatOpenID(ctx context.Context, userID, appid string) (string, error) {
	openid, err := a.users.WeChatOpenID(ctx, userID, appid)
	if errors.Is(err, userdomain.ErrNotFound) {
		return "", nil
	}
	return openid, err
}

// billingWeChatMini 是 billing 渠道（小程序虚拟支付）要的小程序能力，用小程序登录的配置（user 的 WECHAT_MINI_*）构造：
// 与登录是同一个小程序，不另读一份配置。没配小程序时返回 nil。
func billingWeChatMini(cfg user.WeChatAppCredentials, metrics *httpclient.Metrics) billing.WeChatMini {
	if !cfg.Enabled() {
		return nil
	}
	tokens, err := miniapp.New(miniapp.Config{AppID: cfg.AppID, Secret: cfg.Secret, Metrics: metrics})
	if err != nil {
		panic("app: mini program credentials passed config but do not build: " + err.Error())
	}
	sessions := oauth.NewWeChatMiniSessions(oauth.WeChatApp{AppID: cfg.AppID, Secret: cfg.Secret}, oauth.WeChatOptions{Metrics: metrics})
	return weChatMini{Client: tokens, WeChatMiniSessions: sessions}
}

// weChatMini 组合小程序的 access_token（AppID、AccessToken）和 code2session（Session）。
type weChatMini struct {
	*miniapp.Client
	*oauth.WeChatMiniSessions
}
