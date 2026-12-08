package domaintest

import (
	"context"
	"errors"
	"testing"
	"uuid"

	"app.local/internal/modules/user/domain"
)

// AvatarFiles 是 domain.AvatarFiles 的内存 fake：Usable 是 fileID → 上传者，URLs 是 fileID → 地址。
type AvatarFiles struct {
	Usable map[string]string
	URLs   map[string]string
}

func (f *AvatarFiles) UsableAvatar(_ context.Context, userID, fileID string) error {
	if f.Usable[fileID] != userID || userID == "" {
		return domain.ErrAvatarFileInvalid
	}
	return nil
}

func (f *AvatarFiles) AvatarURLs(_ context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	for _, id := range ids {
		if u, ok := f.URLs[id]; ok {
			out[id] = u
		}
	}
	return out, nil
}

// AvatarFixtures 是 AvatarFiles 契约的场景：User 上传并已发布的头像 Usable；另一个用户的头像 OtherUser；User 上传的、
// 用途不是头像的已发布文件 OtherPurpose；User 申请了但还没发布的头像 NotReady。
type AvatarFixtures struct {
	User, Usable, OtherUser, OtherPurpose, NotReady string
}

// RunAvatarFilesContract 是 domain.AvatarFiles 的契约，fake 和组合根的适配器跑同一套用例。
func RunAvatarFilesContract(t *testing.T, setup func(t *testing.T) (domain.AvatarFiles, AvatarFixtures)) {
	files, fx := setup(t)
	ctx := t.Context()
	if err := files.UsableAvatar(ctx, fx.User, fx.Usable); err != nil {
		t.Errorf("自己的已发布头像 UsableAvatar = %v", err)
	}
	for name, id := range map[string]string{
		"他人的文件": fx.OtherUser, "其它用途": fx.OtherPurpose, "还没发布": fx.NotReady, "不存在": uuid.NewV7().String(),
	} {
		if err := files.UsableAvatar(ctx, fx.User, id); !errors.Is(err, domain.ErrAvatarFileInvalid) {
			t.Errorf("%s: UsableAvatar = %v, want ErrAvatarFileInvalid", name, err)
		}
	}
	urls, err := files.AvatarURLs(ctx, []string{fx.Usable, fx.NotReady, uuid.NewV7().String()})
	if err != nil {
		t.Fatal(err)
	}
	if len(urls) != 1 || urls[fx.Usable] == "" {
		t.Errorf("AvatarURLs = %v，只有已发布的文件有地址", urls)
	}
	if empty, err := files.AvatarURLs(ctx, nil); err != nil || len(empty) != 0 {
		t.Errorf("空列表 AvatarURLs = %v %v", empty, err)
	}
}
