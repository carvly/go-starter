package app

import (
	"context"
	"slices"

	"app.local/internal/modules/file"
	"app.local/internal/modules/user"
	userdomain "app.local/internal/modules/user/domain"
)

// fileUserPurposes 把 user 声明的上传用途翻译成文件模块的用途（上传者是前台用户）。
func fileUserPurposes(m *user.Module) []file.Purpose {
	var out []file.Purpose
	for _, p := range m.UploadPurposes() {
		out = append(out, file.Purpose{Name: p.Name, Uploader: file.OwnerUser, Public: p.Public, MaxBytes: p.MaxBytes, MIME: p.MIME})
	}
	return out
}

// filePageOrigins 是带会话的页面：前台网页（CORS 允许的来源）和后台。公开文件的域名不能与它们同站。
func filePageOrigins(in *Infra) []string {
	return append(slices.Clone(in.Config.CORS.AllowOrigins), in.Config.HTTP.AdminOrigin)
}

// fileUsers 用 user 的公开资料查询实现文件模块的 OwnerDirectory：不存在或已注销的用户不算。每日清扫据此找出已注销的
// 上传者。
type fileUsers struct {
	users *userdomain.Service
}

func (a fileUsers) LiveUsers(ctx context.Context, ids []string) (map[string]bool, error) {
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
