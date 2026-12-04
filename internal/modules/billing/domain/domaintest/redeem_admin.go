package domaintest

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
)

func (f *Store) RedeemBatchByKey(_ context.Context, staffID, key string) (*domain.RedeemBatch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, b := range f.redeemBatches {
		if b.CreatedBy == staffID && b.IdempotencyKey == key {
			return clone(b), nil
		}
	}
	return nil, domain.ErrRedeemBatchNotFound
}

func (f *Store) redeemBatchDetail(b *domain.RedeemBatch) *domain.RedeemBatchDetail {
	d := &domain.RedeemBatchDetail{Batch: clone(b)}
	for _, c := range f.redeemCodes {
		if c.BatchID != b.ID {
			continue
		}
		switch c.Status {
		case domain.RedeemCodeUnused:
			d.Stats.Unused++
		case domain.RedeemCodeVoided:
			d.Stats.Voided++
		}
		if c.AwardID != "" {
			d.Stats.Redeemed++
			if a := f.awards[c.AwardID]; a != nil && a.RevokedAt != nil {
				d.Stats.Revoked++
			}
		}
	}
	return d
}

func (f *Store) ListRedeemBatches(_ context.Context, filter domain.RedeemBatchFilter, p page.Request) (page.Result[*domain.RedeemBatchDetail], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.RedeemBatchDetail
	for _, b := range f.redeemBatches {
		if (len(filter.Status) == 0 || slices.Contains(filter.Status, b.Status)) && (filter.ProductID == "" || b.ProductID == filter.ProductID) {
			out = append(out, f.redeemBatchDetail(b))
		}
	}
	slices.SortFunc(out, func(a, b *domain.RedeemBatchDetail) int {
		return cmp.Or(b.Batch.CreatedAt.Compare(a.Batch.CreatedAt), strings.Compare(b.Batch.ID, a.Batch.ID))
	})
	return resultPage(out, p), nil
}

func (f *Store) RedeemBatchDetail(_ context.Context, id string) (*domain.RedeemBatchDetail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.redeemBatches[id]
	if !ok {
		return nil, domain.ErrRedeemBatchNotFound
	}
	return f.redeemBatchDetail(b), nil
}
