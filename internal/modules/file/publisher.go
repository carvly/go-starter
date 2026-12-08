package file

import (
	"context"

	"app.local/internal/modules/file/domain"
	"app.local/internal/modules/file/jobs"
	"app.local/internal/platform/queue"
)

// publisher 用 queue.Inserter 实现 domain.Publisher，必须在 UnitOfWork.Run 里调用。
type publisher struct {
	q *queue.Inserter
}

func (p publisher) EnqueuePurge(ctx context.Context, owner domain.Owner) error {
	return p.q.InsertTx(ctx, jobs.PurgeArgs{OwnerKind: string(owner.Kind), OwnerID: owner.ID})
}

func (p publisher) EnqueueDelete(ctx context.Context, afterID string) error {
	return p.q.InsertTx(ctx, jobs.DeleteArgs{AfterID: afterID})
}
