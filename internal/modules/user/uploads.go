package user

import "app.local/internal/modules/user/domain"

// AvatarPurpose 是用户头像的上传用途名，发布后不能改名（进对象 key 前缀和文件记录）。
const AvatarPurpose = "user_avatar"

// UploadPurpose 是 user 声明的上传用途。模块之间不能 import，所以用 user 自己的类型声明，组合根翻译成文件模块的用途。
type UploadPurpose struct {
	Name     string
	Public   bool
	MaxBytes int64
	MIME     []string
}

// UploadPurposes 是 user 需要的上传用途：头像（公开、5 MiB、jpeg / png / webp）。
func (m *Module) UploadPurposes() []UploadPurpose {
	return []UploadPurpose{{Name: AvatarPurpose, Public: true, MaxBytes: 5 << 20, MIME: []string{"image/jpeg", "image/png", "image/webp"}}}
}

// AvatarFiles 是上传头像用到的文件能力（规则见 domain.AvatarFiles），由组合根用文件模块实现。
type AvatarFiles = domain.AvatarFiles

// SetFiles 在组合根完成模块构造后登记文件能力，用独立一行登记。没有登记时 PATCH /v1/me 带 avatar_file_id 返回
// avatar_upload_unavailable，已有的上传头像退回外链。
func (m *Module) SetFiles(f AvatarFiles) {
	m.Service.SetAvatarFiles(f)
}
