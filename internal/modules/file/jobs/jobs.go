// Package jobs 是 file 的 river 适配层：每小时清理、删除对象的续批链、所有者注销的分批清理、每日清扫与对象存储前提
// 检查。业务规则都在 domain.Service 里，这里只做参数转换。
package jobs

import (
	"context"
	"time"

	"github.com/riverqueue/river"

	"app.local/internal/kit/logctx"
	"app.local/internal/modules/file/domain"
)

// Files 由 domain.Service 实现。
type Files interface {
	Cleanup(ctx context.Context) error
	DeleteBatch(ctx context.Context, afterID string) error
	PurgeOwner(ctx context.Context, owner domain.Owner) error
	SweepDeletedOwners(ctx context.Context) (int, error)
}

// DeleteTimeout 是调用对象存储删除的任务（file_delete、file_purge）的超时：每批至多 domain.DeleteBatchSize 个文件、
// 每个 domain.DeleteCallsPerFile 次调用，每次最长 httpclient.DefaultTimeout，顺序执行最坏约 400 秒；river 默认的 1 分钟
// 不够。三者的关系由 jobs 的测试检查。
const DeleteTimeout = 10 * time.Minute

// CleanupArgs 是每小时的清理，参数每次都相同。
type CleanupArgs struct{}

func (CleanupArgs) Kind() string { return "file_cleanup" }

type CleanupWorker struct {
	river.WorkerDefaults[CleanupArgs]
	files Files
}

func NewCleanupWorker(f Files) *CleanupWorker { return &CleanupWorker{files: f} }

func (w *CleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	return w.files.Cleanup(ctx)
}

// DeleteArgs 是删除对象的一批：AfterID 之后（按主键）deleting 且确认保护期已过的文件，空串从头开始。
type DeleteArgs struct {
	AfterID string `json:"after_id"`
}

func (DeleteArgs) Kind() string { return "file_delete" }

type DeleteWorker struct {
	river.WorkerDefaults[DeleteArgs]
	files Files
}

func NewDeleteWorker(f Files) *DeleteWorker { return &DeleteWorker{files: f} }

func (w *DeleteWorker) Work(ctx context.Context, job *river.Job[DeleteArgs]) error {
	return w.files.DeleteBatch(ctx, job.Args.AfterID)
}

func (w *DeleteWorker) Timeout(*river.Job[DeleteArgs]) time.Duration { return DeleteTimeout }

// PurgeArgs 是一个所有者的一批文件（注销的即时清理和每日清扫共用）。不用唯一任务：river 的唯一状态必须包含 running，
// 运行中的任务会挡住它自己续入的下一批。
type PurgeArgs struct {
	OwnerKind string `json:"owner_kind"`
	OwnerID   string `json:"owner_id"`
}

func (PurgeArgs) Kind() string { return "file_purge" }

type PurgeWorker struct {
	river.WorkerDefaults[PurgeArgs]
	files Files
}

func NewPurgeWorker(f Files) *PurgeWorker { return &PurgeWorker{files: f} }

func (w *PurgeWorker) Work(ctx context.Context, job *river.Job[PurgeArgs]) error {
	owner := domain.Owner{Kind: domain.OwnerKind(job.Args.OwnerKind), ID: job.Args.OwnerID}
	if owner.Kind == domain.OwnerUser {
		ctx = logctx.WithUserID(ctx, owner.ID)
	}
	return w.files.PurgeOwner(ctx, owner)
}

func (w *PurgeWorker) Timeout(*river.Job[PurgeArgs]) time.Duration { return DeleteTimeout }

// SweepArgs 是每日清扫：已注销用户的文件，以及对象存储的前提（Bucket 从未开启版本控制）。
type SweepArgs struct{}

func (SweepArgs) Kind() string { return "file_sweep" }

type SweepWorker struct {
	river.WorkerDefaults[SweepArgs]
	files Files
	// check 是对象存储前提的检查，结果记日志和指标；只发现运维误改，不改变其它进程的状态。
	check func(ctx context.Context) error
}

func NewSweepWorker(f Files, check func(ctx context.Context) error) *SweepWorker {
	return &SweepWorker{files: f, check: check}
}

func (w *SweepWorker) Work(ctx context.Context, _ *river.Job[SweepArgs]) error {
	checkErr := w.check(ctx)
	if _, err := w.files.SweepDeletedOwners(ctx); err != nil {
		return err
	}
	return checkErr
}
