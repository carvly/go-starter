package domaintest

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"app.local/internal/modules/billing/domain"
)

// ---- RedeemRepository ----

func (f *Store) CreateRedeemBatch(_ context.Context, b *domain.RedeemBatch, hashes []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if b.IdempotencyKey != "" {
		for _, existing := range f.redeemBatches {
			if existing.CreatedBy == b.CreatedBy && existing.IdempotencyKey == b.IdempotencyKey {
				return domain.ErrRedeemBatchKeyTaken
			}
		}
	}
	b.CreatedAt = f.now()
	f.redeemBatches[b.ID] = clone(b)
	for _, h := range hashes {
		f.redeemCodes[h] = &domain.RedeemCode{Hash: h, BatchID: b.ID, Status: domain.RedeemCodeUnused}
	}
	return nil
}

func (f *Store) GetRedeemBatch(_ context.Context, id string) (*domain.RedeemBatch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.redeemBatches[id]
	if !ok {
		return nil, domain.ErrRedeemBatchNotFound
	}
	return clone(b), nil
}

func (f *Store) ClaimRedeemCode(_ context.Context, hash, userID string, at time.Time) (*domain.RedeemCode, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.redeemCodes[hash]
	if !ok || c.Status != domain.RedeemCodeUnused {
		return nil, domain.ErrRedeemCodeInvalid
	}
	c.Status, c.RedeemedBy, c.RedeemedAt = domain.RedeemCodeRedeemed, userID, &at
	return clone(c), nil
}

func (f *Store) GetRedeemCode(_ context.Context, hash string) (*domain.RedeemCode, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.redeemCodes[hash]
	if !ok {
		return nil, domain.ErrRedeemCodeInvalid
	}
	return clone(c), nil
}

func (f *Store) InsertRedeemClaim(_ context.Context, batchID, userID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := batchID + "|" + userID
	if f.redeemClaims[k] {
		return false, nil
	}
	f.redeemClaims[k] = true
	return true, nil
}

func (f *Store) SetRedeemCodeAward(_ context.Context, hash, awardID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.redeemCodes[hash]; ok {
		c.AwardID = awardID
	}
	return nil
}

func (f *Store) VoidRedeemBatch(_ context.Context, id, staffID, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.redeemBatches[id]
	if !ok {
		return domain.ErrRedeemBatchNotFound
	}
	b.Status, b.VoidedBy, b.VoidReason = domain.RedeemBatchVoided, staffID, reason
	for _, c := range f.redeemCodes {
		if c.BatchID == id && c.Status == domain.RedeemCodeUnused {
			c.Status = domain.RedeemCodeVoided
		}
	}
	return nil
}

func (f *Store) VoidRedeemCode(_ context.Context, hash, staffID, reason string) (*domain.RedeemCode, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.redeemCodes[hash]
	if !ok {
		return nil, domain.ErrRedeemCodeInvalid
	}
	before := clone(c)
	c.Status, c.VoidedBy, c.VoidReason = domain.RedeemCodeVoided, staffID, reason
	return before, nil
}

func (f *Store) RedeemedAwards(_ context.Context, batchID string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for _, c := range f.redeemCodes {
		if c.BatchID == batchID && c.AwardID != "" {
			out = append(out, c.AwardID)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (f *Store) ActiveRedeemBatches(context.Context) ([]*domain.RedeemBatch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.RedeemBatch{}
	for _, b := range f.redeemBatches {
		if b.Status == domain.RedeemBatchActive {
			out = append(out, clone(b))
		}
	}
	slices.SortFunc(out, func(a, b *domain.RedeemBatch) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}
