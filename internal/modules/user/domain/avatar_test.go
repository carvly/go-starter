package domain_test

import (
	"errors"
	"testing"

	"app.local/internal/modules/user/domain"
	"app.local/internal/modules/user/domain/domaintest"
)

func TestFakeAvatarFiles_Contract(t *testing.T) {
	domaintest.RunAvatarFilesContract(t, func(*testing.T) (domain.AvatarFiles, domaintest.AvatarFixtures) {
		fx := domaintest.AvatarFixtures{User: "u1", Usable: "f1", OtherUser: "f2", OtherPurpose: "f3", NotReady: "f4"}
		return &domaintest.AvatarFiles{
			Usable: map[string]string{"f1": "u1", "f2": "u2"},
			URLs:   map[string]string{"f1": "https://files.test/f1.png", "f2": "https://files.test/f2.png", "f3": "https://files.test/f3.png"},
		}, fx
	})
}

func newAvatarUser(t *testing.T, svc *domain.Service, fakes *domaintest.Fakes) *domain.User {
	t.Helper()
	u := domaintest.ValidUser()
	u.Status, u.AvatarUrl, u.AvatarFileID = domain.UserStatusActive, "https://wx.qlogo.cn/a.png", ""
	if err := fakes.Users.Create(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestUpdateMe_UploadedAvatar(t *testing.T) {
	svc, fakes := newAccountService()
	u := newAvatarUser(t, svc, fakes)
	fileID := "0193c3a0-0000-7000-8000-0000000000aa"

	if _, err := svc.UpdateMe(t.Context(), u.ID, nil, nil, &fileID); !errors.Is(err, domain.ErrAvatarUploadUnavailable) {
		t.Fatalf("没有登记文件能力时 error = %v", err)
	}
	files := &domaintest.AvatarFiles{Usable: map[string]string{fileID: u.ID}, URLs: map[string]string{fileID: "https://files.test/a.png"}}
	svc.SetAvatarFiles(files)
	other := "0193c3a0-0000-7000-8000-0000000000bb"
	if _, err := svc.UpdateMe(t.Context(), u.ID, nil, nil, &other); !errors.Is(err, domain.ErrAvatarFileInvalid) {
		t.Fatalf("不可用的文件 error = %v", err)
	}

	got, err := svc.UpdateMe(t.Context(), u.ID, nil, nil, &fileID)
	if err != nil {
		t.Fatal(err)
	}
	if got.AvatarFileID != fileID || got.AvatarUrl != "https://files.test/a.png" {
		t.Errorf("上传头像后 = %q %q", got.AvatarFileID, got.AvatarUrl)
	}
	profiles, err := svc.GetPublicProfiles(t.Context(), []string{u.ID})
	if err != nil || profiles[u.ID].AvatarURL != "https://files.test/a.png" {
		t.Errorf("公开资料的头像 = %v %v", profiles[u.ID].AvatarURL, err)
	}

	// 文件被删除（解析不到）时退回外链。
	delete(files.URLs, fileID)
	if v, _ := svc.Get(t.Context(), u.ID); v.AvatarUrl != "https://wx.qlogo.cn/a.png" {
		t.Errorf("解析不到时头像 = %q, 应退回外链", v.AvatarUrl)
	}

	ext := "https://example.com/b.png"
	got, err = svc.UpdateMe(t.Context(), u.ID, nil, &ext, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.AvatarFileID != "" || got.AvatarUrl != ext {
		t.Errorf("改外链头像后 = %q %q，应清掉上传的头像", got.AvatarFileID, got.AvatarUrl)
	}
}

// 注销提交之后，头像写入不再生效（写入带 status = 'active' 条件），注销也清掉上传的头像。
func TestUpdateMe_AfterDeletionDoesNotWriteAvatar(t *testing.T) {
	svc, fakes := newAccountService()
	u := newAvatarUser(t, svc, fakes)
	fileID := "0193c3a0-0000-7000-8000-0000000000aa"
	svc.SetAvatarFiles(&domaintest.AvatarFiles{Usable: map[string]string{fileID: u.ID}, URLs: map[string]string{}})
	if _, err := svc.UpdateMe(t.Context(), u.ID, nil, nil, &fileID); err != nil {
		t.Fatal(err)
	}
	if err := fakes.Users.MarkDeleted(t.Context(), u.ID); err != nil {
		t.Fatal(err)
	}
	if v, _ := fakes.Users.GetByID(t.Context(), u.ID); v.AvatarFileID != "" {
		t.Error("注销没有清掉上传的头像")
	}
	if _, err := svc.UpdateMe(t.Context(), u.ID, nil, nil, &fileID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("注销后写头像 error = %v, want ErrNotFound", err)
	}
	if v, _ := fakes.Users.GetByID(t.Context(), u.ID); v.AvatarFileID != "" {
		t.Error("注销后的行重新出现了头像引用")
	}
}
