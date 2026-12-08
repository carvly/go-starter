package jobs_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"app.local/internal/modules/file/domain"
	"app.local/internal/modules/file/jobs"
	"app.local/internal/platform/httpclient"
)

// Kind 是存量任务的格式，发布后不能改名。
func TestKinds(t *testing.T) {
	for got, want := range map[string]string{
		jobs.CleanupArgs{}.Kind(): "file_cleanup",
		jobs.DeleteArgs{}.Kind():  "file_delete",
		jobs.PurgeArgs{}.Kind():   "file_purge",
		jobs.SweepArgs{}.Kind():   "file_sweep",
	} {
		if got != want {
			t.Errorf("Kind = %q, want %q", got, want)
		}
	}
}

// 删除任务顺序调用对象存储：批次 × 每文件调用数 × 单次超时，再留一分钟余量，必须小于任务超时，否则持续的慢响应会让
// 任务反复超时、永远做不完。
func TestDeleteTimeout_CoversWorstCaseBatch(t *testing.T) {
	worst := domain.DeleteBatchSize*domain.DeleteCallsPerFile*httpclient.DefaultTimeout + time.Minute
	if jobs.DeleteTimeout < worst {
		t.Errorf("DeleteTimeout = %s, 最坏情况需要 %s", jobs.DeleteTimeout, worst)
	}
	if got := jobs.NewDeleteWorker(nil).Timeout(nil); got != jobs.DeleteTimeout {
		t.Errorf("file_delete Timeout = %s", got)
	}
	if got := jobs.NewPurgeWorker(nil).Timeout(nil); got != jobs.DeleteTimeout {
		t.Errorf("file_purge Timeout = %s", got)
	}
}

type fakeFiles struct {
	purged []domain.Owner
	swept  int
}

func (f *fakeFiles) Cleanup(context.Context) error             { return nil }
func (f *fakeFiles) DeleteBatch(context.Context, string) error { return nil }
func (f *fakeFiles) PurgeOwner(_ context.Context, o domain.Owner) error {
	f.purged = append(f.purged, o)
	return nil
}
func (f *fakeFiles) SweepDeletedOwners(context.Context) (int, error) { f.swept++; return 0, nil }

func TestPurgeWorker_PassesOwner(t *testing.T) {
	f := &fakeFiles{}
	err := jobs.NewPurgeWorker(f).Work(t.Context(), &river.Job[jobs.PurgeArgs]{Args: jobs.PurgeArgs{OwnerKind: "user", OwnerID: "u1"}})
	if err != nil || len(f.purged) != 1 || f.purged[0] != (domain.Owner{Kind: domain.OwnerUser, ID: "u1"}) {
		t.Errorf("purged = %v %v", f.purged, err)
	}
}

// 前提检查失败不挡住清扫，但任务报告错误。
func TestSweepWorker_RunsSweepEvenWhenCheckFails(t *testing.T) {
	f := &fakeFiles{}
	checkErr := errors.New("versioning enabled")
	err := jobs.NewSweepWorker(f, func(context.Context) error { return checkErr }).Work(t.Context(), &river.Job[jobs.SweepArgs]{})
	if !errors.Is(err, checkErr) || f.swept != 1 {
		t.Errorf("err = %v, swept = %d", err, f.swept)
	}
}
