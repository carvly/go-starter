//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"app.local/internal/kit/uow"
	"app.local/internal/modules/file"
	"app.local/internal/modules/file/domain"
	"app.local/internal/modules/file/domain/domaintest"
	"app.local/internal/modules/file/postgres"
	"app.local/internal/platform/postgres/pgtest"
)

func TestRepository_Contract(t *testing.T) {
	domaintest.RunRepositoryContract(t, func(t *testing.T) (domain.Repository, uow.UnitOfWork) {
		handle := pgtest.Handle(t, file.Migrations)
		return postgres.NewRepository(handle), handle
	})
}

func TestCounterRepository_Contract(t *testing.T) {
	domaintest.RunCounterContract(t, func(t *testing.T) (domain.CounterRepository, uow.UnitOfWork) {
		handle := pgtest.Handle(t, file.Migrations)
		return postgres.NewCounterRepository(handle), handle
	})
}

// 大量确认并发：行锁让"检查次数 + 登记"串行，数据库计数不超过上限，超出的返回 ErrAttemptsExceeded，对象存储的复制
// 也不超过上限。
func TestService_ConcurrentCompletesRespectAttemptLimit(t *testing.T) {
	handle := pgtest.Handle(t, file.Migrations)
	store := domaintest.NewStore()
	purposes := &domain.Purposes{}
	purposes.Add("user", domain.Purpose{Name: "user_avatar", Uploader: domain.OwnerUser, Public: true, MaxBytes: 1024, MIME: []string{"image/png"}})
	svc := domain.NewService(domain.Deps{
		Files: postgres.NewRepository(handle), Counters: postgres.NewCounterRepository(handle), Store: store,
		Publisher: &domaintest.Publisher{}, UoW: handle, Purposes: purposes, Config: domain.DefaultConfig(),
	})
	owner := domain.Owner{Kind: domain.OwnerUser, ID: "0193c3a0-0000-7000-8000-000000000001"}
	up, err := svc.CreateUpload(t.Context(), domain.UploadRequest{Owner: owner, Purpose: "user_avatar", ContentType: "image/png", Size: 8})
	if err != nil {
		t.Fatal(err)
	}
	// 每次复制都按源 ETag 不符失败：确认一直停在 pending，每个请求都会走到登记那一步。
	store.Put(domain.BucketPrivate, domain.StagingKey(up.File.ID), "image/png", []byte("\x89PNG\r\n\x1a\n"))
	store.Before = func(op string, _ domain.Bucket, _ string) error {
		if op == "Copy" {
			return domain.ErrPreconditionFailed
		}
		return nil
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	exceeded := 0
	for range 30 {
		wg.Go(func() {
			_, err := svc.Complete(context.Background(), owner, up.File.ID)
			if errors.Is(err, domain.ErrAttemptsExceeded) {
				mu.Lock()
				exceeded++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	got, err := postgres.NewRepository(handle).Get(t.Context(), up.File.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CompleteAttempts != 10 || exceeded != 20 {
		t.Errorf("attempts = %d, exceeded = %d, want 10 / 20", got.CompleteAttempts, exceeded)
	}
	if n := store.Calls("Copy"); n > 10 {
		t.Errorf("复制了 %d 次, 上限 10", n)
	}
}
