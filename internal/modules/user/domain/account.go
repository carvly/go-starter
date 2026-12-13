package domain

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"app.local/internal/kit/page"
	"app.local/internal/modules/user/events"
)

// fallbackDisplayName 是建号时的兜底昵称：登录方式没有昵称（手机号、小程序入口）或昵称为空时使用
// （见 internal/modules/user/docs/user.md）。
const fallbackDisplayName = "用户"

// ProviderWeChat 是 user_identities.provider 的取值（微信，含四个入口）。
const ProviderWeChat = "wechat"

func normalizeDisplayName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return fallbackDisplayName
	}
	if utf8.RuneCountInString(name) > 64 {
		r := []rune(name)
		name = string(r[:64])
	}
	return name
}

func normalizeAvatarURL(avatar string) string {
	if utf8.RuneCountInString(avatar) > 1024 {
		return ""
	}
	return avatar
}

// profileOf 只收第三方的昵称和头像；第三方邮箱不落库。
func profileOf(ext ExternalIdentity) map[string]any {
	m := map[string]any{}
	if ext.Name != "" {
		m["name"] = ext.Name
	}
	if ext.AvatarURL != "" {
		m["avatar_url"] = ext.AvatarURL
	}
	return m
}

// SortFields 是列表允许排序的字段，DefaultSort 是默认排序。
var (
	SortFields  = []string{"created_at", "last_login_at"}
	DefaultSort = page.Sort{Field: "created_at", Desc: true}
)

func (s *Service) List(ctx context.Context, f UserFilter, sort page.Sort, p page.Request) (page.Result[*User], error) {
	f.Keyword = strings.TrimSpace(f.Keyword)
	if id, err := uuid.Parse(f.Keyword); err == nil {
		f.ID, f.Keyword = id.String(), "" // 管理员从工单里贴来的用户 ID，按 ID 精确查找
	}
	r, err := s.users.List(ctx, f, sort, p)
	if err != nil {
		return page.Result[*User]{}, fmt.Errorf("list users: %w", err)
	}
	if err := s.resolveAvatars(ctx, r.Items...); err != nil {
		return page.Result[*User]{}, fmt.Errorf("list users: %w", err)
	}
	return r, nil
}

func (s *Service) Get(ctx context.Context, id string) (*User, error) {
	v, err := s.users.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}
	if err := s.resolveAvatars(ctx, v); err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}
	return v, nil
}

// SignedUpAt 是用户的注册时间，用户不存在时返回 ErrNotFound。
func (s *Service) SignedUpAt(ctx context.Context, id string) (time.Time, error) {
	v, err := s.users.GetByID(ctx, id)
	if err != nil {
		return time.Time{}, fmt.Errorf("get user: %w", err)
	}
	return v.CreatedAt, nil
}

// Disable 在同一个事务里停用账号并吊销全部会话。
// Disable 停用账号并吊销它全部的会话，两者在同一个事务里。吊销必须是改状态之后的另一条语句：改状态会等并发登录
// 释放用户行锁，只有之后开始的语句才看得到那次登录刚提交的会话（同一条语句里的数据修改 CTE 用的是语句开始时的
// 快照，会漏掉它，账号再启用时这个会话就复活了）。
func (s *Service) Disable(ctx context.Context, id string) (*User, error) {
	var v *User
	err := s.uow.Run(ctx, func(ctx context.Context) error {
		var err error
		if v, err = s.users.Disable(ctx, id); err != nil {
			return err
		}
		return s.sessions.RevokeAllByUser(ctx, id)
	})
	if err != nil {
		return nil, fmt.Errorf("disable user: %w", err)
	}
	if err := s.resolveAvatars(ctx, v); err != nil {
		return nil, fmt.Errorf("disable user: %w", err)
	}
	return v, nil
}

func (s *Service) Enable(ctx context.Context, id string) (*User, error) {
	v, err := s.users.Enable(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("enable user: %w", err)
	}
	if err := s.resolveAvatars(ctx, v); err != nil {
		return nil, fmt.Errorf("enable user: %w", err)
	}
	return v, nil
}

// UpdateMe 是 PATCH /v1/me。上传的头像在写库之前经文件能力校验（归属、用途、已发布）；写库带 status = 'active'
// 条件，与注销串行，注销之后不会把头像写回。avatarURL 和 avatarFileID 最多一个非 nil（由接入层保证）。
func (s *Service) UpdateMe(ctx context.Context, id string, displayName, avatarURL, avatarFileID *string) (*User, error) {
	if displayName == nil && avatarURL == nil && avatarFileID == nil {
		return nil, fmt.Errorf("update me: %w", ErrNothingToUpdate)
	}
	var u ProfileUpdate
	if displayName != nil {
		v := normalizeDisplayName(*displayName)
		u.DisplayName = &v
	}
	if avatarURL != nil {
		v := normalizeAvatarURL(*avatarURL)
		u.AvatarURL = &v
	}
	if avatarFileID != nil {
		if s.files == nil {
			return nil, fmt.Errorf("update me: %w", ErrAvatarUploadUnavailable)
		}
		if err := s.files.UsableAvatar(ctx, id, *avatarFileID); err != nil {
			return nil, fmt.Errorf("update me: %w", err)
		}
		u.AvatarFileID = avatarFileID
	}
	v, err := s.users.UpdateProfile(ctx, id, u)
	if err != nil {
		return nil, fmt.Errorf("update me: %w", err)
	}
	if err := s.resolveAvatars(ctx, v); err != nil {
		return nil, fmt.Errorf("update me: %w", err)
	}
	return v, nil
}

// resolveAvatars 把有上传头像的用户的 AvatarUrl 换成上传头像的地址；解析不到（文件已删除、没有登记文件能力）时保留外链。
// 不把拼好的地址存进 users：换公开域名时存量地址就全错了。
func (s *Service) resolveAvatars(ctx context.Context, users ...*User) error {
	if s.files == nil {
		return nil
	}
	var ids []string
	for _, v := range users {
		if v != nil && v.AvatarFileID != "" {
			ids = append(ids, v.AvatarFileID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	urls, err := s.files.AvatarURLs(ctx, ids)
	if err != nil {
		return fmt.Errorf("resolve avatars: %w", err)
	}
	for _, v := range users {
		if u, ok := urls[v.AvatarFileID]; ok && v.AvatarFileID != "" {
			v.AvatarUrl = u
		}
	}
	return nil
}

// DeleteMe 是账号注销（†：最近验证已由前台 server 按 spec 的 recent_auth 检查）：先做注销前置检查（checkDeletion，acknowledged 是用户确认过的
// 事项），再把状态置 deleted、清空昵称头像、吊销全部会话、删除全部登录方式和微信 openid，并在同一事务里发布
// user_deleted 让各模块清理数据。
func (s *Service) DeleteMe(ctx context.Context, userID string, acknowledged []string) error {
	if err := s.checkDeletion(ctx, userID, acknowledged); err != nil {
		return err
	}
	return s.uow.Run(ctx, func(ctx context.Context) error {
		if err := s.users.MarkDeleted(ctx, userID); err != nil {
			return fmt.Errorf("delete me: %w", err)
		}
		if err := s.sessions.RevokeAllByUser(ctx, userID); err != nil {
			return fmt.Errorf("delete me: %w", err)
		}
		idns, err := s.identities.ListByUser(ctx, userID)
		if err != nil {
			return fmt.Errorf("delete me: %w", err)
		}
		for _, idn := range idns {
			if err := s.identities.Delete(ctx, idn.ID); err != nil {
				return fmt.Errorf("delete me: %w", err)
			}
		}
		if err := s.openIDs.DeleteByUser(ctx, userID); err != nil {
			return fmt.Errorf("delete me: %w", err)
		}
		return s.publisher.PublishUserDeleted(ctx, events.UserDeleted{
			UserID:     userID,
			OccurredAt: time.Now(),
		})
	})
}
