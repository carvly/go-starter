package domain

import (
	"context"
	"fmt"
	"log/slog"
)

// expireBatch 是每小时清理一次最多置为 deleting 的过期 pending 行数；剩下的下一小时继续。
const expireBatch = 1000

// ownerSweepBatch 是每日清扫每次向 user 查询的所有者数。
const ownerSweepBatch = 500

// Cleanup 是每小时的清理：只执行 SQL（过期 pending → deleting、物理删除过期的 deleted 行和上传计数），然后从头入队
// 一条删除对象的续批链。不调用对象存储。
func (s *Service) Cleanup(ctx context.Context) error {
	expired, err := s.files.ExpirePending(ctx, s.cfg.CompleteWindow, s.cfg.Protection, expireBatch)
	if err != nil {
		return fmt.Errorf("file cleanup: expire pending: %w", err)
	}
	purged, err := s.files.PurgeDeleted(ctx, s.cfg.DeletedRetention)
	if err != nil {
		return fmt.Errorf("file cleanup: purge deleted: %w", err)
	}
	counters, err := s.counters.PurgeOlderThan(ctx, s.cfg.CounterRetentionDays)
	if err != nil {
		return fmt.Errorf("file cleanup: purge counters: %w", err)
	}
	if expired > 0 || purged > 0 || counters > 0 {
		s.logger.InfoContext(ctx, "file: cleanup", slog.Int("expired", expired), slog.Int64("purged_rows", purged),
			slog.Int64("purged_counters", counters))
	}
	if err := s.uow.Run(ctx, func(ctx context.Context) error { return s.publisher.EnqueueDelete(ctx, "") }); err != nil {
		return fmt.Errorf("file cleanup: enqueue delete: %w", err)
	}
	return nil
}

// DeleteBatch 删除 afterID 之后一批 deleting 且确认保护期已过的文件的对象（正式 key 和暂存 key），再置为 deleted。
// 取满一批时先入队下一批（游标是本批最大 id），所以删除失败不会中断续批；游标单调递增，链在有限步内结束。删除失败的行
// 仍是 deleting，由下一小时从头开始的新链重试。
func (s *Service) DeleteBatch(ctx context.Context, afterID string) error {
	files, err := s.files.DeletableAfter(ctx, afterID, s.cfg.Protection, DeleteBatchSize)
	if err != nil {
		return fmt.Errorf("file delete: %w", err)
	}
	if len(files) == DeleteBatchSize {
		next := files[len(files)-1].ID
		if err := s.uow.Run(ctx, func(ctx context.Context) error { return s.publisher.EnqueueDelete(ctx, next) }); err != nil {
			return fmt.Errorf("file delete: enqueue next batch: %w", err)
		}
	}
	return s.deleteFiles(ctx, "file delete", files)
}

// DeleteUserData 是用户注销的即时清理：只在事务里入队 file_purge，不执行全量 UPDATE。幂等。
func (s *Service) DeleteUserData(ctx context.Context, userID string) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
		return s.publisher.EnqueuePurge(ctx, Owner{Kind: OwnerUser, ID: userID})
	})
}

// PurgeOwner 处理所有者的一批文件：一条 UPDATE ... RETURNING 把至多一批 pending/ready 置为 deleting，标满一批时在同一个
// 事务里续入下一批，之后删除本批中确认保护期已过的对象并置为 deleted；保护期内的留给定时清理。已是 deleting 的行不参与
// 选批，否则保护期内的行会占满批次。允许重复入队和并发执行：状态迁移带条件，删除幂等。
func (s *Service) PurgeOwner(ctx context.Context, owner Owner) error {
	var marked []Marked
	err := s.uow.Run(ctx, func(ctx context.Context) error {
		var err error
		if marked, err = s.files.MarkOwnerDeleting(ctx, owner, s.cfg.Protection, DeleteBatchSize); err != nil {
			return err
		}
		if len(marked) == DeleteBatchSize {
			return s.publisher.EnqueuePurge(ctx, owner)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("file purge: %w", err)
	}
	var due []File
	for _, m := range marked {
		if !m.InFlight {
			due = append(due, m.File)
		}
	}
	return s.deleteFiles(ctx, "file purge", due)
}

// deleteFiles 逐个删除对象并置为 deleted：单个文件失败只记日志，不挡住同批其它文件；最后报告失败条数交给 river 记录。
// 失败的行仍是 deleting，由 file_delete 的下一条链重试。
func (s *Service) deleteFiles(ctx context.Context, op string, files []File) error {
	failed := 0
	for i := range files {
		if err := s.deleteFile(ctx, &files[i]); err != nil {
			failed++
			s.logger.ErrorContext(ctx, "file: delete objects", slog.String("file_id", files[i].ID), slog.Any("error", err))
		}
	}
	if failed > 0 {
		return fmt.Errorf("%s: %d of %d file(s) failed, retried by the next file_delete chain", op, failed, len(files))
	}
	return nil
}

func (s *Service) deleteFile(ctx context.Context, f *File) error {
	if s.store != nil {
		if err := s.store.Delete(ctx, f.Bucket(), f.ObjectKey); err != nil {
			return err
		}
		if err := s.store.Delete(ctx, BucketPrivate, StagingKey(f.ID)); err != nil {
			return err
		}
	}
	return s.files.MarkDeleted(ctx, f.ID)
}

// SweepDeletedOwners 是每日清扫：分批找出有未删除文件、但已注销或已不存在的用户，入队 file_purge。补偿滚动部署期间
// 旧 worker 没登记清理器、任务重试耗尽，以及注销前已通过鉴权的在途请求在即时清理之后又建或确认的文件。
func (s *Service) SweepDeletedOwners(ctx context.Context) (int, error) {
	after, n := "", 0
	for {
		ids, err := s.files.OwnersAfter(ctx, OwnerUser, after, ownerSweepBatch)
		if err != nil || len(ids) == 0 {
			return n, err
		}
		live, err := s.owners.LiveUsers(ctx, ids)
		if err != nil {
			return n, fmt.Errorf("file sweep: %w", err)
		}
		for _, id := range ids {
			if live[id] {
				continue
			}
			owner := Owner{Kind: OwnerUser, ID: id}
			if err := s.uow.Run(ctx, func(ctx context.Context) error { return s.publisher.EnqueuePurge(ctx, owner) }); err != nil {
				return n, fmt.Errorf("file sweep: %w", err)
			}
			n++
		}
		if len(ids) < ownerSweepBatch {
			if n > 0 {
				s.logger.InfoContext(ctx, "file: swept files of deleted users", slog.Int("users", n))
			}
			return n, nil
		}
		after = ids[len(ids)-1]
	}
}
