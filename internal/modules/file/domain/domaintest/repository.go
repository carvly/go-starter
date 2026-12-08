// Package domaintest 是 file 的测试替身（内存 Repository、对象存储、发布方）和 Repository 契约，只能在测试里导入。
package domaintest

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"app.local/internal/modules/file/domain"
)

// Clock 是 fake 的"数据库时钟"，测试可以拨动。
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

func NewClock() *Clock { return &Clock{now: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)} }

// Now 每次调用前进 1 微秒，同 Postgres 里先后两条语句的 now() 一样严格递增。
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(time.Microsecond)
	return c.now
}

func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Repository 是 domain.Repository 的内存实现，语义与 Postgres 实现相同（契约测试覆盖）。
type Repository struct {
	mu    sync.Mutex
	clock *Clock
	byID  map[string]*domain.File
}

func NewRepository(clock *Clock) *Repository {
	return &Repository{clock: clock, byID: map[string]*domain.File{}}
}

func (r *Repository) Insert(_ context.Context, f *domain.File) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.clock.Now()
	v := *f
	v.Status, v.CreatedAt, v.UpdatedAt = domain.StatusPending, now, now
	r.byID[f.ID] = &v
	f.CreatedAt, f.UpdatedAt, f.Status = now, now, domain.StatusPending
	return nil
}

func (r *Repository) Get(_ context.Context, id string) (*domain.File, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.byID[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return new(*f), nil
}

func (r *Repository) GetMany(_ context.Context, ids []string) (map[string]*domain.File, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]*domain.File{}
	for _, id := range ids {
		if f, ok := r.byID[id]; ok {
			out[id] = new(*f)
		}
	}
	return out, nil
}

// Lock 在内存里没有行锁：并发由 mu 串行化每个方法，beginAttempt 的"检查 + 登记"在 fake 里不是原子的，
// 并发上限由 Postgres 的契约测试和集成测试覆盖。
func (r *Repository) Lock(ctx context.Context, id string) (*domain.File, time.Time, error) {
	f, err := r.Get(ctx, id)
	return f, r.clock.Now(), err
}

func (r *Repository) RecordAttempt(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.byID[id]
	if !ok {
		return domain.ErrNotFound
	}
	now := r.clock.Now()
	f.CompleteAttempts++
	f.LastAttemptAt, f.UpdatedAt = &now, now
	return nil
}

func (r *Repository) MarkReady(_ context.Context, id, etag, mime string, size int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.byID[id]
	if !ok || f.Status != domain.StatusPending {
		return false, nil
	}
	now := r.clock.Now()
	f.Status, f.ETag, f.MIME, f.Size, f.ReadyAt, f.UpdatedAt = domain.StatusReady, etag, mime, size, &now, now
	return true, nil
}

func (r *Repository) Reject(_ context.Context, id string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.byID[id]
	if !ok || f.Status != domain.StatusPending {
		return false, nil
	}
	r.toDeleting(f)
	return true, nil
}

func (r *Repository) toDeleting(f *domain.File) {
	now := r.clock.Now()
	f.Status, f.DeletingAt, f.UpdatedAt = domain.StatusDeleting, &now, now
}

func (r *Repository) inFlight(f *domain.File, protection time.Duration) bool {
	return f.LastAttemptAt != nil && !f.LastAttemptAt.Before(r.clock.Now().Add(-protection))
}

func (r *Repository) sorted() []*domain.File {
	out := make([]*domain.File, 0, len(r.byID))
	for _, f := range r.byID {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b *domain.File) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

func (r *Repository) ExpirePending(_ context.Context, window, protection time.Duration, limit int) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, f := range r.sorted() {
		if n >= limit {
			break
		}
		if f.Status == domain.StatusPending && f.CreatedAt.Before(r.clock.Now().Add(-window)) && !r.inFlight(f, protection) {
			r.toDeleting(f)
			n++
		}
	}
	return n, nil
}

func (r *Repository) DeletableAfter(_ context.Context, afterID string, protection time.Duration, limit int) ([]domain.File, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []domain.File
	for _, f := range r.sorted() {
		if len(out) >= limit {
			break
		}
		if f.ID > afterID && f.Status == domain.StatusDeleting && !r.inFlight(f, protection) {
			out = append(out, *f)
		}
	}
	return out, nil
}

func (r *Repository) MarkDeleted(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.byID[id]
	if !ok || f.Status != domain.StatusDeleting {
		return nil
	}
	now := r.clock.Now()
	f.Status, f.DeletedAt, f.UpdatedAt = domain.StatusDeleted, &now, now
	return nil
}

func (r *Repository) MarkOwnerDeleting(_ context.Context, owner domain.Owner, protection time.Duration, limit int) ([]domain.Marked, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []domain.Marked
	for _, f := range r.sorted() {
		if len(out) >= limit {
			break
		}
		if f.Owner == owner && (f.Status == domain.StatusPending || f.Status == domain.StatusReady) {
			r.toDeleting(f)
			out = append(out, domain.Marked{File: *f, InFlight: r.inFlight(f, protection)})
		}
	}
	return out, nil
}

func (r *Repository) OwnersAfter(_ context.Context, kind domain.OwnerKind, afterID string, limit int) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := map[string]bool{}
	for _, f := range r.byID {
		if f.Owner.Kind == kind && f.Status != domain.StatusDeleted && f.Owner.ID > afterID {
			seen[f.Owner.ID] = true
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	slices.Sort(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r *Repository) PurgeDeleted(_ context.Context, olderThan time.Duration) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var n int64
	for id, f := range r.byID {
		if f.Status == domain.StatusDeleted && f.DeletedAt.Before(r.clock.Now().Add(-olderThan)) {
			delete(r.byID, id)
			n++
		}
	}
	return n, nil
}

// Set 直接改一行，用来构造测试场景。
func (r *Repository) Set(f *domain.File) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byID[f.ID] = new(*f)
}

var _ domain.Repository = (*Repository)(nil)

// Counters 是 domain.CounterRepository 的内存实现。
type Counters struct {
	mu    sync.Mutex
	clock *Clock
	n     map[string]int64
	bytes map[string]int64
}

func NewCounters(clock *Clock) *Counters {
	return &Counters{clock: clock, n: map[string]int64{}, bytes: map[string]int64{}}
}

func (c *Counters) Consume(_ context.Context, owner domain.Owner, size int64, q domain.Quota) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	day := c.clock.Now().UTC().Format(time.DateOnly)
	ok := day + "/" + string(owner.Kind) + "/" + owner.ID
	all := day + "/*"
	if (q.OwnerDailyUploads > 0 && c.n[ok]+1 > q.OwnerDailyUploads) || (q.OwnerDailyBytes > 0 && c.bytes[ok]+size > q.OwnerDailyBytes) {
		return domain.ErrQuotaExceeded
	}
	if q.DailyBytesBudget > 0 && c.bytes[all]+size > q.DailyBytesBudget {
		return domain.ErrBudgetExhausted
	}
	c.n[ok]++
	c.bytes[ok] += size
	c.n[all]++
	c.bytes[all] += size
	return nil
}

func (c *Counters) PurgeOlderThan(context.Context, int) (int64, error) { return 0, nil }

var _ domain.CounterRepository = (*Counters)(nil)
