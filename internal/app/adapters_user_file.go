package app

import (
	"context"
	"errors"

	filedomain "app.local/internal/modules/file/domain"
	"app.local/internal/modules/user"
	userdomain "app.local/internal/modules/user/domain"
)

// userFiles 用文件模块实现 user 的 AvatarFiles：头像必须是该用户上传、用途是头像、已发布的文件，文件模块的错误翻译成
// user 自己的。
type userFiles struct {
	files *filedomain.Service
}

func (a userFiles) UsableAvatar(ctx context.Context, userID, fileID string) error {
	err := a.files.Usable(ctx, fileID, filedomain.Owner{Kind: filedomain.OwnerUser, ID: userID}, user.AvatarPurpose)
	if errors.Is(err, filedomain.ErrNotUsable) {
		return userdomain.ErrAvatarFileInvalid
	}
	return err
}

func (a userFiles) AvatarURLs(ctx context.Context, fileIDs []string) (map[string]string, error) {
	return a.files.PublicURLs(ctx, fileIDs)
}
