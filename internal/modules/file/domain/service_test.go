package domain_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"app.local/internal/kit/uow/uowtest"
	"app.local/internal/modules/file/domain"
	"app.local/internal/modules/file/domain/domaintest"
)

var (
	pngData   = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 60)...)
	pngOther  = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{2}, 60)...)
	jpegData  = append([]byte("\xff\xd8\xff\xe0"), bytes.Repeat([]byte{3}, 64)...)
	alice     = domain.Owner{Kind: domain.OwnerUser, ID: "0193c3a0-0000-7000-8000-000000000001"}
	bob       = domain.Owner{Kind: domain.OwnerUser, ID: "0193c3a0-0000-7000-8000-000000000002"}
	avatar    = domain.Purpose{Name: "user_avatar", Uploader: domain.OwnerUser, Public: true, MaxBytes: 1024, MIME: []string{"image/png", "image/jpeg"}}
	privateID = domain.Purpose{Name: "user_idcard", Uploader: domain.OwnerUser, MaxBytes: 1024, MIME: []string{"image/png"}}
)

type harness struct {
	svc    *domain.Service
	repo   *domaintest.Repository
	store  *domaintest.Store
	pub    *domaintest.Publisher
	clock  *domaintest.Clock
	owners *domaintest.Owners
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	clock := domaintest.NewClock()
	h := &harness{
		repo: domaintest.NewRepository(clock), store: domaintest.NewStore(), pub: &domaintest.Publisher{}, clock: clock,
		owners: &domaintest.Owners{Live: map[string]bool{alice.ID: true, bob.ID: true}},
	}
	purposes := &domain.Purposes{}
	purposes.Add("user", avatar, privateID)
	h.svc = domain.NewService(domain.Deps{
		Files: h.repo, Counters: domaintest.NewCounters(clock), Store: h.store, Owners: h.owners, Publisher: h.pub,
		UoW: uowtest.Immediate{}, Purposes: purposes, Config: domain.DefaultConfig(), Now: clock.Now,
	})
	return h
}

// upload 申请上传并模拟客户端把 data 直传到暂存区。
func (h *harness) upload(t *testing.T, owner domain.Owner, purpose, ct string, data []byte) *domain.File {
	t.Helper()
	up, err := h.svc.CreateUpload(t.Context(), domain.UploadRequest{Owner: owner, Purpose: purpose, ContentType: ct, Size: int64(len(data)), Filename: "a.png"})
	if err != nil {
		t.Fatal(err)
	}
	h.store.Put(domain.BucketPrivate, domain.StagingKey(up.File.ID), ct, data)
	return up.File
}

func (h *harness) complete(t *testing.T, owner domain.Owner, id string) *domain.File {
	t.Helper()
	f, err := h.svc.Complete(t.Context(), owner, id)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// assertPublished 检查不变量 1：ready 文件的正式对象就是 want，ETag 等于 files.etag。
func (h *harness) assertPublished(t *testing.T, id string, want []byte) {
	t.Helper()
	f, err := h.repo.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != domain.StatusReady {
		t.Fatalf("status = %s, want ready", f.Status)
	}
	o, ok := h.store.Object(f.Bucket(), f.ObjectKey)
	if !ok {
		t.Fatal("正式对象不存在")
	}
	if !bytes.Equal(o.Data, want) {
		t.Error("正式对象的内容不是期望的那一份")
	}
	if o.ETag != f.ETag {
		t.Errorf("files.etag = %s, 正式对象 ETag = %s", f.ETag, o.ETag)
	}
	if f.MIME != o.ContentType || f.Size != int64(len(o.Data)) {
		t.Errorf("files 记录的类型、大小 = %s %d, 正式对象 = %s %d", f.MIME, f.Size, o.ContentType, len(o.Data))
	}
}

func TestComplete_PublishesCheckedContentToFixedKey(t *testing.T) {
	h := newHarness(t)
	f := h.upload(t, alice, "user_avatar", "image/png", pngData)
	got := h.complete(t, alice, f.ID)
	if got.Status != domain.StatusReady || got.ObjectKey != f.ObjectKey {
		t.Fatalf("complete = %+v", got)
	}
	h.assertPublished(t, f.ID, pngData)
	o, _ := h.store.Object(domain.BucketPublic, f.ObjectKey)
	if o.CacheControl != "public, max-age=86400" || o.ContentType != "image/png" {
		t.Errorf("正式对象的 Cache-Control、Content-Type = %q %q", o.CacheControl, o.ContentType)
	}
	if again := h.complete(t, alice, f.ID); again.ETag != got.ETag {
		t.Error("ready 之后再确认返回了不同的结果")
	}
	urls, err := h.svc.PublicURLs(t.Context(), []string{f.ID})
	if err != nil || urls[f.ID] != "https://files.test/"+f.ObjectKey {
		t.Errorf("PublicURLs = %v %v", urls, err)
	}
}

func TestComplete_PrivatePurposeStaysInPrivateBucket(t *testing.T) {
	h := newHarness(t)
	f := h.upload(t, alice, "user_idcard", "image/png", pngData)
	h.complete(t, alice, f.ID)
	if _, ok := h.store.Object(domain.BucketPublic, f.ObjectKey); ok {
		t.Error("私有文件出现在公开 Bucket")
	}
	h.assertPublished(t, f.ID, pngData)
	if urls, _ := h.svc.PublicURLs(t.Context(), []string{f.ID}); len(urls) != 0 {
		t.Errorf("私有文件解析出了公开地址 %v", urls)
	}
}

// 确认后用同一组 fields 再上传另一份同大小、同类型的内容，再确认：正式对象不变。
func TestComplete_ReuploadAfterReadyDoesNotChangePublishedObject(t *testing.T) {
	h := newHarness(t)
	f := h.upload(t, alice, "user_avatar", "image/png", pngData)
	h.complete(t, alice, f.ID)
	h.store.Put(domain.BucketPrivate, domain.StagingKey(f.ID), "image/png", pngOther)
	h.complete(t, alice, f.ID)
	h.assertPublished(t, f.ID, pngData)
}

// 检查与复制之间暂存内容被换：源 ETag 条件失败，本次 409；重新确认发布新内容。
func TestComplete_StagingReplacedBetweenCheckAndCopy(t *testing.T) {
	h := newHarness(t)
	f := h.upload(t, alice, "user_avatar", "image/png", pngData)
	h.store.Before = func(op string, _ domain.Bucket, _ string) error {
		if op == "Copy" {
			h.store.Before = nil
			h.store.Put(domain.BucketPrivate, domain.StagingKey(f.ID), "image/png", pngOther)
		}
		return nil
	}
	if _, err := h.svc.Complete(t.Context(), alice, f.ID); !errors.Is(err, domain.ErrContentChanged) {
		t.Fatalf("error = %v, want ErrContentChanged", err)
	}
	if _, ok := h.store.Object(domain.BucketPublic, f.ObjectKey); ok {
		t.Fatal("源 ETag 不符时仍然发布了")
	}
	h.complete(t, alice, f.ID)
	h.assertPublished(t, f.ID, pngOther)
}

// 两个确认并发、暂存 ETag 不同：A 检查了 X，B 在 A 复制之前检查并发布了 Y，暂存又换回 X。A 的复制得到
// FileAlreadyExists，两边返回同一个结果，写库用的是正式对象自己的 ETag。
func TestComplete_ConcurrentWithDifferentContentKeepsFirstPublished(t *testing.T) {
	h := newHarness(t)
	f := h.upload(t, alice, "user_avatar", "image/png", pngData)
	var b *domain.File
	copies := 0
	h.store.Before = func(op string, _ domain.Bucket, _ string) error {
		if op != "Copy" {
			return nil
		}
		copies++
		if copies == 1 {
			h.store.Put(domain.BucketPrivate, domain.StagingKey(f.ID), "image/png", pngOther)
			var err error
			if b, err = h.svc.Complete(context.Background(), alice, f.ID); err != nil {
				t.Errorf("B: %v", err)
			}
			h.store.Put(domain.BucketPrivate, domain.StagingKey(f.ID), "image/png", pngData)
		}
		return nil
	}
	a := h.complete(t, alice, f.ID)
	if b == nil || a.ETag != b.ETag {
		t.Fatalf("两个确认的结果不同：A %v B %v", a, b)
	}
	h.assertPublished(t, f.ID, pngOther)
	if a.ETag != domaintest.CopiedETag(pngOther) {
		t.Error("冲突路径写入的 ETag 不是正式对象自己的")
	}
}

func TestComplete_ConcurrentWithSameContentIsIdempotent(t *testing.T) {
	h := newHarness(t)
	f := h.upload(t, alice, "user_avatar", "image/png", pngData)
	var b *domain.File
	h.store.Before = func(op string, _ domain.Bucket, _ string) error {
		if op == "Copy" && b == nil {
			h.store.Before = nil
			var err error
			if b, err = h.svc.Complete(context.Background(), alice, f.ID); err != nil {
				t.Errorf("B: %v", err)
			}
		}
		return nil
	}
	a := h.complete(t, alice, f.ID)
	if b == nil || a.ETag != b.ETag {
		t.Fatal("结果不幂等")
	}
	h.assertPublished(t, f.ID, pngData)
}

// Copy 完成后、数据库生效前崩溃：重试发现正式对象已存在，即使暂存内容已改变，也恢复原正式对象，不再检查和复制。
func TestComplete_RecoversAfterCrashBetweenCopyAndReady(t *testing.T) {
	h := newHarness(t)
	f := h.upload(t, alice, "user_avatar", "image/png", pngData)
	src, _ := h.store.Object(domain.BucketPrivate, domain.StagingKey(f.ID))
	if _, err := h.store.Copy(t.Context(), domain.CopyInput{
		SrcBucket: domain.BucketPrivate, SrcKey: domain.StagingKey(f.ID), SrcETag: src.ETag,
		DstBucket: domain.BucketPublic, DstKey: f.ObjectKey, ContentType: "image/png",
	}); err != nil {
		t.Fatal(err)
	}
	h.store.Put(domain.BucketPrivate, domain.StagingKey(f.ID), "image/jpeg", jpegData)
	copies := h.store.Calls("Copy")
	got := h.complete(t, alice, f.ID)
	h.assertPublished(t, f.ID, pngData)
	if got.ETag != domaintest.CopiedETag(pngData) {
		t.Error("恢复路径写入的 ETag 不是正式对象自己的")
	}
	if h.store.Calls("Copy") != copies || h.store.Calls("ReadPrefix") != 0 {
		t.Error("恢复时又检查或复制了暂存内容")
	}
}

func TestComplete_RejectsMismatchedContent(t *testing.T) {
	for name, tc := range map[string]struct {
		ct   string
		data []byte
	}{
		"嗅探出的类型不符":      {"image/png", append(jpegData[:4:4], bytes.Repeat([]byte{3}, 64)...)},
		"HEAD 的类型与声明不符": {"image/jpeg", pngData},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			up, err := h.svc.CreateUpload(t.Context(), domain.UploadRequest{Owner: alice, Purpose: "user_avatar", ContentType: "image/png", Size: int64(len(tc.data))})
			if err != nil {
				t.Fatal(err)
			}
			h.store.Put(domain.BucketPrivate, domain.StagingKey(up.File.ID), tc.ct, tc.data)
			if _, err := h.svc.Complete(t.Context(), alice, up.File.ID); !errors.Is(err, domain.ErrContentRejected) {
				t.Fatalf("error = %v, want ErrContentRejected", err)
			}
			if f, _ := h.repo.Get(t.Context(), up.File.ID); f.Status != domain.StatusDeleting {
				t.Errorf("被拒后 status = %s", f.Status)
			}
			if _, err := h.svc.Complete(t.Context(), alice, up.File.ID); !errors.Is(err, domain.ErrNotFound) {
				t.Errorf("被拒后再确认 error = %v", err)
			}
		})
	}
	t.Run("大小不符", func(t *testing.T) {
		h := newHarness(t)
		up, _ := h.svc.CreateUpload(t.Context(), domain.UploadRequest{Owner: alice, Purpose: "user_avatar", ContentType: "image/png", Size: 10})
		h.store.Put(domain.BucketPrivate, domain.StagingKey(up.File.ID), "image/png", pngData)
		if _, err := h.svc.Complete(t.Context(), alice, up.File.ID); !errors.Is(err, domain.ErrContentRejected) {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestComplete_OwnershipWindowAndAttemptLimit(t *testing.T) {
	h := newHarness(t)
	f := h.upload(t, alice, "user_avatar", "image/png", pngData)
	if _, err := h.svc.Complete(t.Context(), bob, f.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("他人确认 error = %v", err)
	}

	missing, err := h.svc.CreateUpload(t.Context(), domain.UploadRequest{Owner: alice, Purpose: "user_avatar", ContentType: "image/png", Size: 68})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		if _, err := h.svc.Complete(t.Context(), alice, missing.File.ID); !errors.Is(err, domain.ErrNotUploaded) {
			t.Fatalf("第 %d 次 error = %v, want ErrNotUploaded", i+1, err)
		}
	}
	if _, err := h.svc.Complete(t.Context(), alice, missing.File.ID); !errors.Is(err, domain.ErrAttemptsExceeded) {
		t.Fatalf("第 11 次 error = %v, want ErrAttemptsExceeded", err)
	}
	if got, _ := h.repo.Get(t.Context(), missing.File.ID); got.CompleteAttempts != 10 {
		t.Errorf("attempts = %d, want 10", got.CompleteAttempts)
	}

	h.clock.Advance(61 * time.Minute)
	if _, err := h.svc.Complete(t.Context(), alice, f.ID); !errors.Is(err, domain.ErrUploadExpired) {
		t.Errorf("超过 1 小时 error = %v, want ErrUploadExpired", err)
	}
}

// 确认次数用尽后 Copy 已完成的文件不再恢复，按未确认处理：定时清理删除正式对象和暂存对象。
func TestComplete_AttemptsExhaustedAfterCopyIsCleanedUp(t *testing.T) {
	h := newHarness(t)
	f := h.upload(t, alice, "user_avatar", "image/png", pngData)
	stored, _ := h.repo.Get(t.Context(), f.ID)
	stored.CompleteAttempts = 10
	h.repo.Set(stored)
	src, _ := h.store.Object(domain.BucketPrivate, domain.StagingKey(f.ID))
	if _, err := h.store.Copy(t.Context(), domain.CopyInput{SrcBucket: domain.BucketPrivate, SrcKey: domain.StagingKey(f.ID), SrcETag: src.ETag, DstBucket: domain.BucketPublic, DstKey: f.ObjectKey}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Complete(t.Context(), alice, f.ID); !errors.Is(err, domain.ErrAttemptsExceeded) {
		t.Fatalf("error = %v", err)
	}
	h.clock.Advance(2 * time.Hour)
	h.runCleanup(t)
	h.assertGone(t, f)
}

// runCleanup 跑一次每小时清理，并把它入队的删除续批链跑完。
func (h *harness) runCleanup(t *testing.T) {
	t.Helper()
	if err := h.svc.Cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.drainDeletes(t)
}

func (h *harness) drainDeletes(t *testing.T) (failed int) {
	t.Helper()
	for steps := 0; len(h.pub.Deletes) > 0; steps++ {
		if steps > 100 {
			t.Fatal("删除续批链没有在有限步内结束")
		}
		after := h.pub.Deletes[0]
		h.pub.Deletes = h.pub.Deletes[1:]
		if err := h.svc.DeleteBatch(t.Context(), after); err != nil {
			failed++
		}
	}
	return failed
}

func (h *harness) assertGone(t *testing.T, f *domain.File) {
	t.Helper()
	got, err := h.repo.Get(t.Context(), f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.StatusDeleted {
		t.Errorf("status = %s, want deleted", got.Status)
	}
	if _, ok := h.store.Object(got.Bucket(), f.ObjectKey); ok {
		t.Error("正式对象还在")
	}
	if _, ok := h.store.Object(domain.BucketPrivate, domain.StagingKey(f.ID)); ok {
		t.Error("暂存对象还在")
	}
}

// 跳过确认：公开域名上不存在该对象，暂存对象随 deleting 一起删除。
func TestCleanup_SkippedCompleteNeverPublishes(t *testing.T) {
	h := newHarness(t)
	f := h.upload(t, alice, "user_avatar", "image/png", pngData)
	if _, ok := h.store.Object(domain.BucketPublic, f.ObjectKey); ok {
		t.Fatal("没确认就出现在公开 Bucket")
	}
	h.clock.Advance(61 * time.Minute)
	h.runCleanup(t)
	h.assertGone(t, f)
}

// 清理与在途 Copy 交错：保护期内不删对象，进入 deleting 立即不可用；保护期后删除两个固定 key，不留孤儿。
func TestPurge_InFlightCompleteIsDeletedAfterProtection(t *testing.T) {
	h := newHarness(t)
	f := h.upload(t, alice, "user_avatar", "image/png", pngData)
	// 确认登记之后、Copy 之前，所有者注销、清理把文件置为 deleting。
	h.store.Before = func(op string, _ domain.Bucket, _ string) error {
		if op == "Copy" {
			h.store.Before = nil
			if err := h.svc.PurgeOwner(context.Background(), alice); err != nil {
				t.Errorf("purge: %v", err)
			}
			h.drainDeletes(t)
		}
		return nil
	}
	if _, err := h.svc.Complete(t.Context(), alice, f.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("进入 deleting 后确认 error = %v, want ErrNotFound", err)
	}
	if _, ok := h.store.Object(domain.BucketPublic, f.ObjectKey); !ok {
		t.Fatal("测试前提：在途的 Copy 已经建出正式对象")
	}
	if err := h.svc.Usable(t.Context(), f.ID, alice, "user_avatar"); !errors.Is(err, domain.ErrNotUsable) {
		t.Errorf("deleting 的文件 Usable = %v", err)
	}
	if urls, _ := h.svc.PublicURLs(t.Context(), []string{f.ID}); len(urls) != 0 {
		t.Error("deleting 的文件仍能解析出地址")
	}
	h.runCleanup(t)
	if _, ok := h.store.Object(domain.BucketPublic, f.ObjectKey); !ok {
		t.Fatal("保护期内删了对象")
	}
	h.clock.Advance(61 * time.Minute)
	h.runCleanup(t)
	h.assertGone(t, f)
}

func TestPurge_BatchesChainAndSkipInFlightRows(t *testing.T) {
	h := newHarness(t)
	var files []*domain.File
	// 超过一批的在途文件（确认刚登记过）占不满后续批次。
	for range domain.DeleteBatchSize + 5 {
		f := h.upload(t, alice, "user_avatar", "image/png", pngData)
		if err := h.repo.RecordAttempt(t.Context(), f.ID); err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	for range 3 {
		f := h.upload(t, alice, "user_avatar", "image/png", pngData)
		h.complete(t, alice, f.ID)
		files = append(files, f)
	}
	if err := h.svc.DeleteUserData(t.Context(), alice.ID); err != nil {
		t.Fatal(err)
	}
	for steps := 0; len(h.pub.Purges) > 0; steps++ {
		if steps > 10 {
			t.Fatal("注销清理链没有结束")
		}
		owner := h.pub.Purges[0]
		h.pub.Purges = h.pub.Purges[1:]
		if err := h.svc.PurgeOwner(t.Context(), owner); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		got, _ := h.repo.Get(t.Context(), f.ID)
		if got.Status != domain.StatusDeleting && got.Status != domain.StatusDeleted {
			t.Errorf("%s status = %s", f.ID, got.Status)
		}
	}
	h.clock.Advance(61 * time.Minute)
	h.runCleanup(t)
	for _, f := range files {
		h.assertGone(t, f)
	}
}

// 即时清理与每日清扫对同一所有者重复执行：幂等；即时清理之后才建出并确认的文件被每日清扫删除。
func TestSweep_CatchesFilesCreatedAfterImmediatePurge(t *testing.T) {
	h := newHarness(t)
	first := h.upload(t, alice, "user_avatar", "image/png", pngData)
	h.complete(t, alice, first.ID)
	keep := h.upload(t, bob, "user_avatar", "image/png", pngData)
	h.complete(t, bob, keep.ID)
	for range 2 {
		if err := h.svc.PurgeOwner(t.Context(), alice); err != nil {
			t.Fatal(err)
		}
	}
	delete(h.owners.Live, alice.ID)
	late := h.upload(t, alice, "user_avatar", "image/png", pngData)
	h.complete(t, alice, late.ID)

	n, err := h.svc.SweepDeletedOwners(t.Context())
	if err != nil || n != 1 || len(h.pub.Purges) != 1 || h.pub.Purges[0] != alice {
		t.Fatalf("sweep = %d %v, purges %v", n, err, h.pub.Purges)
	}
	if err := h.svc.PurgeOwner(t.Context(), alice); err != nil {
		t.Fatal(err)
	}
	// 两个文件都刚确认过，还在保护期内：保护期过后由每小时清理删除。
	h.clock.Advance(61 * time.Minute)
	h.runCleanup(t)
	h.assertGone(t, first)
	h.assertGone(t, late)
	h.assertPublished(t, keep.ID, pngData)
}

// 单个文件删除失败：同批其它文件照常删除，任务报告失败，失败的文件由下一条删除链完成。
func TestDeleteBatch_FailureDoesNotBlockOthers(t *testing.T) {
	h := newHarness(t)
	a := h.upload(t, alice, "user_avatar", "image/png", pngData)
	b := h.upload(t, alice, "user_avatar", "image/png", pngData)
	h.clock.Advance(61 * time.Minute)
	if err := h.svc.Cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.store.Before = func(op string, _ domain.Bucket, key string) error {
		if op == "Delete" && key == domain.StagingKey(a.ID) {
			return domaintest.ErrInjected
		}
		return nil
	}
	if failed := h.drainDeletes(t); failed != 1 {
		t.Fatalf("失败的任务 %d, want 1", failed)
	}
	h.assertGone(t, b)
	if got, _ := h.repo.Get(t.Context(), a.ID); got.Status != domain.StatusDeleting {
		t.Fatalf("失败的文件 status = %s, want deleting", got.Status)
	}
	h.store.Before = nil
	h.runCleanup(t)
	h.assertGone(t, a)
}

// 一批全部删除失败：续批的游标越过它们，链在有限步内结束；ready 文件不被任何删除任务选中。
func TestDeleteBatch_AllFailingBatchStillTerminates(t *testing.T) {
	h := newHarness(t)
	ready := h.upload(t, bob, "user_avatar", "image/png", pngData)
	h.complete(t, bob, ready.ID)
	for range domain.DeleteBatchSize {
		h.upload(t, alice, "user_avatar", "image/png", pngData)
	}
	h.clock.Advance(61 * time.Minute)
	h.store.Before = func(op string, _ domain.Bucket, _ string) error {
		if op == "Delete" {
			return domaintest.ErrInjected
		}
		return nil
	}
	if err := h.svc.Cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if failed := h.drainDeletes(t); failed != 1 {
		t.Errorf("失败的任务 %d, want 1", failed)
	}
	h.store.Before = nil
	h.assertPublished(t, ready.ID, pngData)
}

func TestCheckStorage_RejectsVersionedBuckets(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bucket domain.Bucket
		status domain.VersioningStatus
		public bool
		ok     bool
	}{
		{"从未开启", domain.BucketPublic, domain.VersioningOff, true, true},
		{"私有 Bucket 开启", domain.BucketPrivate, domain.VersioningEnabled, false, false},
		{"公开 Bucket 暂停", domain.BucketPublic, domain.VersioningSuspended, true, false},
		{"没有公开用途时不查公开 Bucket", domain.BucketPublic, domain.VersioningEnabled, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.store.SetVersioning(tc.bucket, tc.status)
			if err := h.svc.CheckStorage(t.Context(), tc.public); (err == nil) != tc.ok {
				t.Errorf("CheckStorage = %v, want ok=%v", err, tc.ok)
			}
		})
	}
	t.Run("查询失败", func(t *testing.T) {
		h := newHarness(t)
		h.store.Before = func(string, domain.Bucket, string) error { return domaintest.ErrInjected }
		if err := h.svc.CheckStorage(t.Context(), true); !errors.Is(err, domaintest.ErrInjected) {
			t.Errorf("CheckStorage = %v", err)
		}
	})
}

func TestCheckStorage_ProbesOverwriteProtection(t *testing.T) {
	t.Run("服务商执行禁止覆盖", func(t *testing.T) {
		h := newHarness(t)
		if err := h.svc.CheckStorage(t.Context(), true); err != nil {
			t.Fatalf("CheckStorage = %v", err)
		}
		if h.store.Calls("Copy") != 1 {
			t.Errorf("没有做复制探测")
		}
		assertNoProbeLeft(t, h.store)
	})
	t.Run("服务商静默覆盖", func(t *testing.T) {
		h := newHarness(t)
		h.store.IgnoreOverwriteProtection = true
		err := h.svc.CheckStorage(t.Context(), true)
		if err == nil || !strings.Contains(err.Error(), "not supported") {
			t.Fatalf("CheckStorage = %v, want 不支持", err)
		}
		assertNoProbeLeft(t, h.store)
	})
	t.Run("探测失败也删除探测对象", func(t *testing.T) {
		h := newHarness(t)
		h.store.Before = func(op string, _ domain.Bucket, _ string) error {
			if op == "Copy" {
				return domaintest.ErrInjected
			}
			return nil
		}
		if err := h.svc.CheckStorage(t.Context(), true); !errors.Is(err, domaintest.ErrInjected) {
			t.Fatalf("CheckStorage = %v", err)
		}
		assertNoProbeLeft(t, h.store)
	})
}

func assertNoProbeLeft(t *testing.T, s *domaintest.Store) {
	t.Helper()
	if keys := s.Keys(domain.BucketPrivate); len(keys) != 0 {
		t.Errorf("探测对象没有删除: %v", keys)
	}
}

func TestUsable(t *testing.T) {
	h := newHarness(t)
	f := h.upload(t, alice, "user_avatar", "image/png", pngData)
	if err := h.svc.Usable(t.Context(), f.ID, alice, "user_avatar"); !errors.Is(err, domain.ErrNotUsable) {
		t.Errorf("pending 的文件 Usable = %v", err)
	}
	h.complete(t, alice, f.ID)
	if err := h.svc.Usable(t.Context(), f.ID, alice, "user_avatar"); err != nil {
		t.Errorf("Usable = %v", err)
	}
	for name, err := range map[string]error{
		"他人的文件": h.svc.Usable(t.Context(), f.ID, bob, "user_avatar"),
		"其他用途":  h.svc.Usable(t.Context(), f.ID, alice, "user_idcard"),
		"不存在":   h.svc.Usable(t.Context(), "0193c3a0-0000-7000-8000-00000000ffff", alice, "user_avatar"),
	} {
		if !errors.Is(err, domain.ErrNotUsable) {
			t.Errorf("%s: Usable = %v", name, err)
		}
	}
}

func TestCreateUpload_Validation(t *testing.T) {
	h := newHarness(t)
	for name, tc := range map[string]struct {
		in   domain.UploadRequest
		want error
	}{
		"未登记的用途": {domain.UploadRequest{Owner: alice, Purpose: "user_other", ContentType: "image/png", Size: 10}, domain.ErrPurposeInvalid},
		"类型不允许":  {domain.UploadRequest{Owner: alice, Purpose: "user_avatar", ContentType: "image/svg+xml", Size: 10}, domain.ErrTypeNotAllowed},
		"太大":     {domain.UploadRequest{Owner: alice, Purpose: "user_avatar", ContentType: "image/png", Size: 1025}, domain.ErrSizeInvalid},
		"空文件":    {domain.UploadRequest{Owner: alice, Purpose: "user_avatar", ContentType: "image/png", Size: 0}, domain.ErrSizeInvalid},
	} {
		if _, err := h.svc.CreateUpload(t.Context(), tc.in); !errors.Is(err, tc.want) {
			t.Errorf("%s: error = %v, want %v", name, err, tc.want)
		}
	}
	up, err := h.svc.CreateUpload(t.Context(), domain.UploadRequest{Owner: alice, Purpose: "user_avatar", ContentType: "image/PNG; charset=binary", Size: 10, Filename: "../x\x00y.png"})
	if err != nil {
		t.Fatal(err)
	}
	if up.File.DeclaredMIME != "image/png" || up.File.OriginalName != "xy.png" || up.File.Visibility != domain.VisibilityPublic {
		t.Errorf("file = %+v", up.File)
	}
	if want := "user_avatar/2026/12/" + up.File.ID + ".png"; up.File.ObjectKey != want {
		t.Errorf("object key = %s, want %s", up.File.ObjectKey, want)
	}
	if up.Fields["key"] != domain.StagingKey(up.File.ID) {
		t.Errorf("表单写的不是暂存 key: %v", up.Fields)
	}
}

func TestCreateUpload_WithoutStorage(t *testing.T) {
	purposes := &domain.Purposes{}
	purposes.Add("user", avatar)
	clock := domaintest.NewClock()
	svc := domain.NewService(domain.Deps{
		Files: domaintest.NewRepository(clock), Counters: domaintest.NewCounters(clock), Publisher: &domaintest.Publisher{},
		UoW: uowtest.Immediate{}, Purposes: purposes, Config: domain.DefaultConfig(),
	})
	if _, err := svc.CreateUpload(t.Context(), domain.UploadRequest{Owner: alice, Purpose: "user_avatar", ContentType: "image/png", Size: 10}); !errors.Is(err, domain.ErrStorageUnavailable) {
		t.Errorf("error = %v, want ErrStorageUnavailable", err)
	}
	if _, err := svc.Complete(t.Context(), alice, "x"); !errors.Is(err, domain.ErrStorageUnavailable) {
		t.Errorf("complete error = %v", err)
	}
	if urls, err := svc.PublicURLs(t.Context(), []string{"x"}); err != nil || len(urls) != 0 {
		t.Errorf("PublicURLs = %v %v", urls, err)
	}
}

func TestPurposes_AddRejectsBadDeclarations(t *testing.T) {
	for name, p := range map[string]domain.Purpose{
		"前缀不符":    {Name: "billing_x", Uploader: domain.OwnerUser, MaxBytes: 1, MIME: []string{"image/png"}},
		"只有前缀":    {Name: "user_", Uploader: domain.OwnerUser, MaxBytes: 1, MIME: []string{"image/png"}},
		"可执行类型":   {Name: "user_svg", Uploader: domain.OwnerUser, MaxBytes: 1, MIME: []string{"image/svg+xml"}},
		"大小为 0":   {Name: "user_zero", Uploader: domain.OwnerUser, MIME: []string{"image/png"}},
		"没有上传者类型": {Name: "user_none", MaxBytes: 1, MIME: []string{"image/png"}},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("没有 panic")
				}
			}()
			(&domain.Purposes{}).Add("user", p)
		})
	}
	t.Run("重复登记", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Error("没有 panic")
			}
		}()
		(&domain.Purposes{}).Add("user", avatar, avatar)
	})
}

var (
	editor     = domain.Owner{Kind: domain.OwnerStaff, ID: "0193c3a0-0000-7000-8000-0000000000e1"}
	cmsPicture = domain.Purpose{Name: "cms_picture", Uploader: domain.OwnerStaff, Public: true, MaxBytes: 1024, MIME: []string{"image/png"}}
)

func newStaffHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	purposes := &domain.Purposes{}
	purposes.Add("user", avatar)
	purposes.Add("cms", cmsPicture)
	h.svc = domain.NewService(domain.Deps{
		Files: h.repo, Counters: domaintest.NewCounters(h.clock), Store: h.store, Owners: h.owners, Publisher: h.pub,
		UoW: uowtest.Immediate{}, Purposes: purposes, Config: domain.DefaultConfig(), Now: h.clock.Now,
	})
	return h
}

// 用途的上传者类型把员工和用户隔开：员工只能用员工的用途，用户只能用用户的用途。
func TestStaffUpload_PurposeUploaderKind(t *testing.T) {
	h := newStaffHarness(t)
	f := h.upload(t, editor, "cms_picture", "image/png", pngData)
	if f.Owner != editor || f.Visibility != domain.VisibilityPublic {
		t.Fatalf("file = %+v", f)
	}
	h.complete(t, editor, f.ID)
	h.assertPublished(t, f.ID, pngData)
	for name, tc := range map[string]struct {
		owner   domain.Owner
		purpose string
	}{
		"员工不能用用户的用途": {editor, "user_avatar"},
		"用户不能用员工的用途": {alice, "cms_picture"},
	} {
		_, err := h.svc.CreateUpload(t.Context(), domain.UploadRequest{Owner: tc.owner, Purpose: tc.purpose, ContentType: "image/png", Size: int64(len(pngData))})
		if !errors.Is(err, domain.ErrPurposeInvalid) {
			t.Errorf("%s: error = %v, want ErrPurposeInvalid", name, err)
		}
	}
}

// 员工上传的文件是业务内容：不随员工账号删除，user 的注销清理和每日清扫都不碰它。
func TestStaffUpload_NotPurgedWithUsers(t *testing.T) {
	h := newStaffHarness(t)
	f := h.upload(t, editor, "cms_picture", "image/png", pngData)
	h.complete(t, editor, f.ID)
	if err := h.svc.PurgeOwner(t.Context(), domain.Owner{Kind: domain.OwnerUser, ID: editor.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.SweepDeletedOwners(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.assertPublished(t, f.ID, pngData)
}
