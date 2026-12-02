package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"app.local/internal/platform/dbtx"
)

// UserDataStore 删除注销用户在 billing 里的权益和额度数据。
type UserDataStore struct {
	handle *dbtx.Handle
}

func NewUserDataStore(handle *dbtx.Handle) *UserDataStore {
	return &UserDataStore{handle: handle}
}

func (r *UserDataStore) DeleteUserData(ctx context.Context, userID string) error {
	return r.handle.Run(ctx, func(ctx context.Context) error {
		q := r.handle.Resolve(ctx)
		for _, stmt := range []string{
			`DELETE FROM reclaim_logs WHERE user_id = $1`,
			`DELETE FROM entitlement_segments WHERE user_id = $1`,
			`DELETE FROM entitlement_states WHERE user_id = $1`,
			`DELETE FROM quota_allowances WHERE user_id = $1`,
			`DELETE FROM quota_buckets WHERE user_id = $1`,
			`DELETE FROM quota_debts WHERE user_id = $1`,
		} {
			if _, err := q.Exec(ctx, stmt, userID); err != nil {
				return fmt.Errorf("postgres: delete billing user data: %w", err)
			}
		}
		return nil
	})
}

func (r *UserDataStore) UserIDsAfter(ctx context.Context, after string, limit int) ([]string, error) {
	if after == "" {
		after = "00000000-0000-0000-0000-000000000000"
	}
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT user_id::text FROM (
			(SELECT DISTINCT user_id FROM entitlement_segments WHERE user_id > $1 ORDER BY user_id LIMIT $2)
			UNION (SELECT user_id FROM entitlement_states WHERE user_id > $1 ORDER BY user_id LIMIT $2)
			UNION (SELECT DISTINCT user_id FROM quota_allowances WHERE user_id > $1 ORDER BY user_id LIMIT $2)
			UNION (SELECT DISTINCT user_id FROM quota_buckets WHERE user_id > $1 ORDER BY user_id LIMIT $2)
			UNION (SELECT DISTINCT user_id FROM quota_debts WHERE user_id > $1 ORDER BY user_id LIMIT $2)
			UNION (SELECT user_id FROM subscriptions WHERE user_id > $1 ORDER BY user_id LIMIT $2)
			UNION (SELECT DISTINCT user_id FROM reclaim_logs WHERE user_id > $1 ORDER BY user_id LIMIT $2)
		) AS ids ORDER BY user_id LIMIT $2`, after, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: billing user ids: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("postgres: billing user ids: %w", err)
	}
	return ids, nil
}
