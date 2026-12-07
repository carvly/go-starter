// Package jobs 是 user 的 river 适配层：过期行清理（oauth_states、验证码和发码计数、过期/已吊销
// 超过保留期的 user_sessions）。
package jobs

import (
	"context"
	"log/slog"

	"github.com/riverqueue/river"

	"app.local/internal/kit/logctx"
	"app.local/internal/modules/user/domain"
)

// CleanupArgs 是定时任务的参数，每次入队都相同；截止时间在 Work 里按当前时间计算。
type CleanupArgs struct{}

func (CleanupArgs) Kind() string { return "user_cleanup" }

// Purger 由 domain.Service 实现。
type Purger interface {
	PurgeExpired(ctx context.Context) (domain.PurgeResult, error)
}

type CleanupWorker struct {
	river.WorkerDefaults[CleanupArgs]
	purger Purger
}

func NewCleanupWorker(p Purger) *CleanupWorker {
	return &CleanupWorker{purger: p}
}

func (w *CleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	r, err := w.purger.PurgeExpired(ctx)
	if err != nil {
		return err
	}
	logctx.From(ctx).InfoContext(ctx, "user: purged expired rows",
		slog.Int64("oauth_states", r.OAuthStates), slog.Int64("user_sessions", r.Sessions),
		slog.Int64("verification_codes", r.VerificationCodes), slog.Int64("verification_counters", r.VerificationCounters))
	return nil
}
