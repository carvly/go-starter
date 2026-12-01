package jobs

import (
	"context"

	"github.com/riverqueue/river"
)

// AwardRevokeArgs 在兑换码批次作废后收回一个已兑换的授予。
type AwardRevokeArgs struct {
	AwardID string `json:"award_id"`
	BatchID string `json:"batch_id"`
	StaffID string `json:"staff_id"`
	Reason  string `json:"reason"`
}

func (AwardRevokeArgs) Kind() string { return "billing_award_revoke" }

func (AwardRevokeArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 10}
}

type AwardRevokeWorker struct {
	river.WorkerDefaults[AwardRevokeArgs]
	ledger Ledger
}

func NewAwardRevokeWorker(l Ledger) *AwardRevokeWorker { return &AwardRevokeWorker{ledger: l} }

func (w *AwardRevokeWorker) Work(ctx context.Context, job *river.Job[AwardRevokeArgs]) error {
	a := job.Args
	return w.ledger.RevokeAwardFromBatch(ctx, a.AwardID, a.BatchID, a.StaffID, a.Reason)
}
