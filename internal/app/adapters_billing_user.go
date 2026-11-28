package app

import (
	"context"
	"errors"

	userdomain "app.local/internal/modules/user/domain"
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
