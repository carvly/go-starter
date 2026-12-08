package app

import (
	"testing"

	"app.local/internal/kit/uow/uowtest"
	filedomain "app.local/internal/modules/file/domain"
	filetest "app.local/internal/modules/file/domain/domaintest"
	"app.local/internal/modules/user"
	userdomain "app.local/internal/modules/user/domain"
	usertest "app.local/internal/modules/user/domain/domaintest"
)

// file 的 OwnerDirectory 契约，用真实的 user Service（仓库是内存 fake）跑适配器。
func TestFileUsers_OwnerDirectoryContract(t *testing.T) {
	filetest.RunOwnerDirectoryContract(t, func(t *testing.T) (filedomain.OwnerDirectory, string, string) {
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
		return fileUsers{userdomain.NewService(deps)}, active.ID, deleted.ID
	})
}

// user 的 AvatarFiles 契约，用真实的 file Service（仓库和对象存储是内存 fake）跑适配器。
func TestUserFiles_AvatarFilesContract(t *testing.T) {
	usertest.RunAvatarFilesContract(t, func(t *testing.T) (userdomain.AvatarFiles, usertest.AvatarFixtures) {
		clock := filetest.NewClock()
		store := filetest.NewStore()
		purposes := &filedomain.Purposes{}
		purposes.Add("user", filedomain.Purpose{Name: user.AvatarPurpose, Uploader: filedomain.OwnerUser, Public: true, MaxBytes: 1 << 20, MIME: []string{"image/png"}})
		purposes.Add("user", filedomain.Purpose{Name: "user_document", Uploader: filedomain.OwnerUser, Public: true, MaxBytes: 1 << 20, MIME: []string{"image/png"}})
		svc := filedomain.NewService(filedomain.Deps{
			Files: filetest.NewRepository(clock), Counters: filetest.NewCounters(clock), Store: store, Publisher: &filetest.Publisher{},
			UoW: uowtest.Immediate{}, Purposes: purposes, Config: filedomain.DefaultConfig(),
		})
		png := []byte("\x89PNG\r\n\x1a\n0123")
		upload := func(owner, purpose string, complete bool) string {
			o := filedomain.Owner{Kind: filedomain.OwnerUser, ID: owner}
			up, err := svc.CreateUpload(t.Context(), filedomain.UploadRequest{Owner: o, Purpose: purpose, ContentType: "image/png", Size: int64(len(png))})
			if err != nil {
				t.Fatal(err)
			}
			store.Put(filedomain.BucketPrivate, filedomain.StagingKey(up.File.ID), "image/png", png)
			if complete {
				if _, err := svc.Complete(t.Context(), o, up.File.ID); err != nil {
					t.Fatal(err)
				}
			}
			return up.File.ID
		}
		u := usertest.ValidUser().ID
		return userFiles{svc}, usertest.AvatarFixtures{
			User:         u,
			Usable:       upload(u, user.AvatarPurpose, true),
			OtherUser:    upload(usertest.ValidUser().ID, user.AvatarPurpose, true),
			OtherPurpose: upload(u, "user_document", true),
			NotReady:     upload(u, user.AvatarPurpose, false),
		}
	})
}

func TestFileUserPurposes_TranslatesDeclarations(t *testing.T) {
	m := &user.Module{}
	got := fileUserPurposes(m)
	if len(got) != 1 || got[0].Name != user.AvatarPurpose || !got[0].Public || got[0].Uploader != filedomain.OwnerUser {
		t.Fatalf("purposes = %+v", got)
	}
	(&filedomain.Purposes{}).Add("user", got...)
}
