package domaintest

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
	"uuid"

	"app.local/internal/kit/uow"
	"app.local/internal/modules/file/domain"
)

// ValidFile 是一份 pending 的公开文件，每次调用的 ID 不同。
func ValidFile(owner string) *domain.File {
	id := uuid.NewV7().String()
	return &domain.File{
		ID: id, Purpose: "user_avatar", Owner: domain.Owner{Kind: domain.OwnerUser, ID: owner},
		Visibility: domain.VisibilityPublic, DeclaredMIME: "image/png", DeclaredSize: 68,
		ObjectKey: "user_avatar/2026/12/" + id + ".png", OriginalName: "a.png", Status: domain.StatusPending,
	}
}

// RunRepositoryContract 是 domain.Repository 的行为契约，内存 fake 和 Postgres 实现跑同一套用例。newRepo 每次返回
// 一个空仓库和它所在的 UnitOfWork。
func RunRepositoryContract(t *testing.T, newRepo func(t *testing.T) (domain.Repository, uow.UnitOfWork)) {
	ctx := context.Background()
	insert := func(t *testing.T, r domain.Repository, f *domain.File) *domain.File {
		t.Helper()
		if err := r.Insert(ctx, f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	get := func(t *testing.T, r domain.Repository, id string) *domain.File {
		t.Helper()
		f, err := r.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	owner := func() string { return uuid.NewV7().String() }

	t.Run("Insert 后 Get、GetMany 读回同样的值，缺失的 ID 不在结果里", func(t *testing.T) {
		r, _ := newRepo(t)
		f := insert(t, r, ValidFile(owner()))
		got := get(t, r, f.ID)
		if got.Purpose != f.Purpose || got.Owner != f.Owner || got.Visibility != f.Visibility || got.DeclaredMIME != f.DeclaredMIME ||
			got.DeclaredSize != f.DeclaredSize || got.ObjectKey != f.ObjectKey || got.OriginalName != f.OriginalName ||
			got.Status != domain.StatusPending || got.CompleteAttempts != 0 || got.LastAttemptAt != nil || got.CreatedAt.IsZero() {
			t.Errorf("读回 = %+v", got)
		}
		if _, err := r.Get(ctx, uuid.NewV7().String()); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("不存在时 error = %v, want ErrNotFound", err)
		}
		many, err := r.GetMany(ctx, []string{f.ID, uuid.NewV7().String()})
		if err != nil {
			t.Fatal(err)
		}
		if len(many) != 1 || many[f.ID] == nil {
			t.Errorf("GetMany = %v", many)
		}
	})

	t.Run("Lock 返回行和数据库时间，RecordAttempt 累加次数并写 last_attempt_at", func(t *testing.T) {
		r, tx := newRepo(t)
		f := insert(t, r, ValidFile(owner()))
		for range 2 {
			err := tx.Run(ctx, func(ctx context.Context) error {
				got, now, err := r.Lock(ctx, f.ID)
				if err != nil {
					return err
				}
				if got.ID != f.ID || now.Before(got.CreatedAt) {
					t.Errorf("Lock = %v %v", got.ID, now)
				}
				return r.RecordAttempt(ctx, f.ID)
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		got := get(t, r, f.ID)
		if got.CompleteAttempts != 2 || got.LastAttemptAt == nil {
			t.Errorf("attempts = %d, last = %v", got.CompleteAttempts, got.LastAttemptAt)
		}
		err := tx.Run(ctx, func(ctx context.Context) error {
			_, _, err := r.Lock(ctx, uuid.NewV7().String())
			return err
		})
		if !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("Lock 不存在的文件 error = %v", err)
		}
	})

	t.Run("MarkReady 和 Reject 只从 pending 迁移", func(t *testing.T) {
		r, _ := newRepo(t)
		f := insert(t, r, ValidFile(owner()))
		ok, err := r.MarkReady(ctx, f.ID, `"E1"`, "image/png", 68)
		if err != nil || !ok {
			t.Fatalf("MarkReady = %v %v", ok, err)
		}
		got := get(t, r, f.ID)
		if got.Status != domain.StatusReady || got.ETag != `"E1"` || got.MIME != "image/png" || got.Size != 68 || got.ReadyAt == nil {
			t.Errorf("ready 后 = %+v", got)
		}
		if ok, _ := r.MarkReady(ctx, f.ID, `"E2"`, "image/png", 68); ok {
			t.Error("ready 的文件再次 MarkReady 成功")
		}
		if ok, _ := r.Reject(ctx, f.ID); ok {
			t.Error("ready 的文件被 Reject")
		}
		if get(t, r, f.ID).ETag != `"E1"` {
			t.Error("ready 之后 ETag 被改")
		}
		g := insert(t, r, ValidFile(owner()))
		if ok, err := r.Reject(ctx, g.ID); err != nil || !ok {
			t.Fatalf("Reject = %v %v", ok, err)
		}
		if got := get(t, r, g.ID); got.Status != domain.StatusDeleting || got.DeletingAt == nil {
			t.Errorf("Reject 后 = %+v", got)
		}
		if ok, _ := r.MarkReady(ctx, g.ID, `"E"`, "image/png", 68); ok {
			t.Error("deleting 的文件被 MarkReady")
		}
	})

	t.Run("ExpirePending 跳过最近有确认的、不碰 ready，遵守上限", func(t *testing.T) {
		r, _ := newRepo(t)
		idle := insert(t, r, ValidFile(owner()))
		busy := insert(t, r, ValidFile(owner()))
		if err := r.RecordAttempt(ctx, busy.ID); err != nil {
			t.Fatal(err)
		}
		ready := insert(t, r, ValidFile(owner()))
		if _, err := r.MarkReady(ctx, ready.ID, `"E"`, "image/png", 68); err != nil {
			t.Fatal(err)
		}
		if n, err := r.ExpirePending(ctx, time.Hour, time.Hour, 10); err != nil || n != 0 {
			t.Fatalf("未到期时 ExpirePending = %d %v", n, err)
		}
		n, err := r.ExpirePending(ctx, 0, time.Hour, 10)
		if err != nil || n != 1 {
			t.Fatalf("ExpirePending = %d %v, want 1", n, err)
		}
		if get(t, r, idle.ID).Status != domain.StatusDeleting || get(t, r, busy.ID).Status != domain.StatusPending ||
			get(t, r, ready.ID).Status != domain.StatusReady {
			t.Error("状态不符")
		}
		if n, err := r.ExpirePending(ctx, 0, 0, 10); err != nil || n != 1 {
			t.Errorf("保护期为 0 时 ExpirePending = %d %v, want 1", n, err)
		}
		for range 3 {
			insert(t, r, ValidFile(owner()))
		}
		if n, _ := r.ExpirePending(ctx, 0, 0, 2); n != 2 {
			t.Errorf("上限 2 时 ExpirePending = %d", n)
		}
	})

	t.Run("DeletableAfter 按主键游标取保护期已过的 deleting，MarkDeleted 只从 deleting 迁移", func(t *testing.T) {
		r, _ := newRepo(t)
		var ids []string
		for range 3 {
			f := insert(t, r, ValidFile(owner()))
			if _, err := r.Reject(ctx, f.ID); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, f.ID)
		}
		busy := insert(t, r, ValidFile(owner()))
		if err := r.RecordAttempt(ctx, busy.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Reject(ctx, busy.ID); err != nil {
			t.Fatal(err)
		}
		insert(t, r, ValidFile(owner())) // pending 不参与
		first, err := r.DeletableAfter(ctx, "", time.Hour, 2)
		if err != nil {
			t.Fatal(err)
		}
		if got := fileIDs(first); !slices.Equal(got, ids[:2]) {
			t.Errorf("第一批 = %v, want %v", got, ids[:2])
		}
		rest, err := r.DeletableAfter(ctx, first[1].ID, time.Hour, 2)
		if err != nil {
			t.Fatal(err)
		}
		if got := fileIDs(rest); !slices.Equal(got, ids[2:]) {
			t.Errorf("第二批 = %v, want %v（保护期内的不取）", got, ids[2:])
		}
		all, _ := r.DeletableAfter(ctx, "", 0, 10)
		if len(all) != 4 {
			t.Errorf("保护期为 0 时取到 %d 个, want 4", len(all))
		}
		if err := r.MarkDeleted(ctx, ids[0]); err != nil {
			t.Fatal(err)
		}
		if got := get(t, r, ids[0]); got.Status != domain.StatusDeleted || got.DeletedAt == nil {
			t.Errorf("MarkDeleted 后 = %+v", got)
		}
		p := insert(t, r, ValidFile(owner()))
		if err := r.MarkDeleted(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
		if get(t, r, p.ID).Status != domain.StatusPending {
			t.Error("pending 的文件被 MarkDeleted")
		}
	})

	t.Run("MarkOwnerDeleting 只标记该所有者的 pending/ready，RETURNING 判断在途，已 deleting 的不参与选批", func(t *testing.T) {
		r, tx := newRepo(t)
		o := owner()
		own := domain.Owner{Kind: domain.OwnerUser, ID: o}
		var busyID string
		for i := range 3 {
			f := insert(t, r, ValidFile(o))
			if i == 0 {
				busyID = f.ID
				if err := r.RecordAttempt(ctx, f.ID); err != nil {
					t.Fatal(err)
				}
			}
			if i == 1 {
				if _, err := r.MarkReady(ctx, f.ID, `"E"`, "image/png", 68); err != nil {
					t.Fatal(err)
				}
			}
		}
		other := insert(t, r, ValidFile(owner()))
		var first []domain.Marked
		err := tx.Run(ctx, func(ctx context.Context) error {
			var err error
			first, err = r.MarkOwnerDeleting(ctx, own, time.Hour, 2)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(first) != 2 {
			t.Fatalf("第一批 %d 个, want 2", len(first))
		}
		second, err := r.MarkOwnerDeleting(ctx, own, time.Hour, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(second) != 1 {
			t.Fatalf("第二批 %d 个, want 1（已 deleting 的不再选中）", len(second))
		}
		for _, m := range append(first, second...) {
			if m.File.Status != domain.StatusDeleting || m.File.Owner != own {
				t.Errorf("标记结果 = %+v", m.File)
			}
			if m.InFlight != (m.File.ID == busyID) {
				t.Errorf("%s InFlight = %v", m.File.ID, m.InFlight)
			}
		}
		if again, _ := r.MarkOwnerDeleting(ctx, own, time.Hour, 2); len(again) != 0 {
			t.Errorf("全部标记后又标出 %d 个", len(again))
		}
		if get(t, r, other.ID).Status != domain.StatusPending {
			t.Error("其他所有者的文件被标记")
		}
	})

	t.Run("OwnersAfter 按游标返回有未删除文件的所有者", func(t *testing.T) {
		r, _ := newRepo(t)
		a, b, c := owner(), owner(), owner()
		insert(t, r, ValidFile(a))
		insert(t, r, ValidFile(a))
		insert(t, r, ValidFile(b))
		gone := insert(t, r, ValidFile(c))
		if _, err := r.Reject(ctx, gone.ID); err != nil {
			t.Fatal(err)
		}
		if err := r.MarkDeleted(ctx, gone.ID); err != nil {
			t.Fatal(err)
		}
		got, err := r.OwnersAfter(ctx, domain.OwnerUser, "", 10)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{a, b}
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("OwnersAfter = %v, want %v", got, want)
		}
		if got, _ := r.OwnersAfter(ctx, domain.OwnerUser, want[0], 10); !slices.Equal(got, want[1:]) {
			t.Errorf("游标之后 = %v", got)
		}
		if got, _ := r.OwnersAfter(ctx, domain.OwnerUser, "", 1); len(got) != 1 {
			t.Errorf("上限 1 时 = %v", got)
		}
	})

	t.Run("其它上传者类型的文件不被 user 的注销清理和每日清扫选中", func(t *testing.T) {
		r, _ := newRepo(t)
		id := owner()
		f := ValidFile(id)
		f.Owner.Kind = "staff"
		insert(t, r, f)
		if got, _ := r.OwnersAfter(ctx, domain.OwnerUser, "", 10); len(got) != 0 {
			t.Errorf("OwnersAfter(user) = %v", got)
		}
		if got, _ := r.OwnersAfter(ctx, "staff", "", 10); !slices.Equal(got, []string{id}) {
			t.Errorf("OwnersAfter(staff) = %v", got)
		}
		if m, _ := r.MarkOwnerDeleting(ctx, domain.Owner{Kind: domain.OwnerUser, ID: id}, time.Hour, 10); len(m) != 0 {
			t.Errorf("同一个 ID 的 user 注销清理选中了 staff 的文件 %v", m)
		}
		if got := get(t, r, f.ID); got.Owner.Kind != "staff" || got.Status != domain.StatusPending {
			t.Errorf("读回 = %+v", got)
		}
	})

	t.Run("PurgeDeleted 只物理删除超过保留期的 deleted 行", func(t *testing.T) {
		r, _ := newRepo(t)
		f := insert(t, r, ValidFile(owner()))
		if _, err := r.Reject(ctx, f.ID); err != nil {
			t.Fatal(err)
		}
		if err := r.MarkDeleted(ctx, f.ID); err != nil {
			t.Fatal(err)
		}
		live := insert(t, r, ValidFile(owner()))
		if n, _ := r.PurgeDeleted(ctx, time.Hour); n != 0 {
			t.Errorf("未到保留期时删了 %d 行", n)
		}
		if n, err := r.PurgeDeleted(ctx, 0); err != nil || n != 1 {
			t.Errorf("PurgeDeleted = %d %v, want 1", n, err)
		}
		if _, err := r.Get(ctx, f.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Error("deleted 行还在")
		}
		get(t, r, live.ID)
	})
}

// RunCounterContract 是 domain.CounterRepository 的契约。Consume 按接口要求在事务里调用，超限时整体回滚。
func RunCounterContract(t *testing.T, newRepo func(t *testing.T) (domain.CounterRepository, uow.UnitOfWork)) {
	t.Run("上传者的次数、字节和全站预算分别限额", func(t *testing.T) {
		repo, tx := newRepo(t)
		r := txCounters{repo, tx}
		a := domain.Owner{Kind: domain.OwnerUser, ID: uuid.NewV7().String()}
		b := domain.Owner{Kind: domain.OwnerUser, ID: uuid.NewV7().String()}
		q := domain.Quota{OwnerDailyUploads: 2, OwnerDailyBytes: 100, DailyBytesBudget: 150}
		if err := r.Consume(t.Context(), a, 40, q); err != nil {
			t.Fatal(err)
		}
		if err := r.Consume(t.Context(), a, 70, q); !errors.Is(err, domain.ErrQuotaExceeded) {
			t.Fatalf("超过字节数 error = %v", err)
		}
		if err := r.Consume(t.Context(), a, 40, q); err != nil {
			t.Fatal(err)
		}
		if err := r.Consume(t.Context(), a, 1, q); !errors.Is(err, domain.ErrQuotaExceeded) {
			t.Fatalf("超过次数 error = %v", err)
		}
		if err := r.Consume(t.Context(), b, 80, q); !errors.Is(err, domain.ErrBudgetExhausted) {
			t.Fatalf("超过全站预算 error = %v", err)
		}
		if err := r.Consume(t.Context(), b, 70, q); err != nil {
			t.Fatalf("预算内 error = %v", err)
		}
		if err := r.Consume(t.Context(), b, 1, domain.Quota{}); err != nil {
			t.Fatalf("不限额时 error = %v", err)
		}
		if _, err := repo.PurgeOlderThan(context.Background(), 7); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("限额超出 int32 范围", func(t *testing.T) {
		repo, tx := newRepo(t)
		r := txCounters{repo, tx}
		owner := domain.Owner{Kind: domain.OwnerUser, ID: uuid.NewV7().String()}
		const big = 1<<31 + 1
		q := domain.Quota{OwnerDailyUploads: big, OwnerDailyBytes: big, DailyBytesBudget: 20 << 30}
		if err := r.Consume(t.Context(), owner, 1<<20, q); err != nil {
			t.Fatal(err)
		}
	})
}

type txCounters struct {
	r  domain.CounterRepository
	tx uow.UnitOfWork
}

func (c txCounters) Consume(ctx context.Context, owner domain.Owner, size int64, q domain.Quota) error {
	return c.tx.Run(ctx, func(ctx context.Context) error { return c.r.Consume(ctx, owner, size, q) })
}

func fileIDs(fs []domain.File) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.ID
	}
	return out
}
