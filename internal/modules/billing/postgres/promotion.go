package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/dbtx"
	platformpg "app.local/internal/platform/postgres"
)

// PromotionRepository 实现 domain.PromotionRepository。
type PromotionRepository struct {
	handle *dbtx.Handle
}

func NewPromotionRepository(handle *dbtx.Handle) *PromotionRepository {
	return &PromotionRepository{handle: handle}
}

const promotionColumns = `id, name, code, product_ids::text[], discount, conditions, total_limit, used, once_per_user,
	starts_at, ends_at, status, version, created_at, updated_at`

func scanPromotion(row pgx.CollectableRow) (*domain.Promotion, error) {
	var v domain.Promotion
	err := row.Scan(&v.ID, &v.Name, &v.Code, &v.ProductIDs, &v.Discount, &v.Conditions, &v.TotalLimit, &v.Used, &v.OncePerUser,
		&v.StartsAt, &v.EndsAt, &v.Status, &v.Version, &v.CreatedAt, &v.UpdatedAt)
	return &v, err
}

func (r *PromotionRepository) CreatePromotion(ctx context.Context, v *domain.Promotion) error {
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO promotions (id, name, code, product_ids, discount, conditions, total_limit, used, once_per_user,
			starts_at, ends_at, status, version, created_at, updated_at)
		VALUES ($1, $2, $3, $4::uuid[], $5, $6, $7, 0, $8, $9, $10, $11, $12, now(), now())
		RETURNING created_at, updated_at`,
		v.ID, v.Name, v.Code, v.ProductIDs, v.Discount, v.Conditions, v.TotalLimit, v.OncePerUser,
		v.StartsAt, v.EndsAt, v.Status, v.Version).Scan(&v.CreatedAt, &v.UpdatedAt)
	if platformpg.UniqueViolation(err) == "uk_promotions_code" {
		return domain.ErrPromotionCodeTaken
	}
	if err != nil {
		return fmt.Errorf("postgres: create promotion: %w", err)
	}
	return nil
}

func (r *PromotionRepository) UpdatePromotion(ctx context.Context, v *domain.Promotion) error {
	q := r.handle.Resolve(ctx)
	err := q.QueryRow(ctx, `
		UPDATE promotions SET name = $3, code = $4, product_ids = $5::uuid[], discount = $6, conditions = $7,
			total_limit = $8, once_per_user = $9, starts_at = $10, ends_at = $11, status = $12, version = version + 1, updated_at = now()
		WHERE id = $1 AND version = $2
		RETURNING used, version, created_at, updated_at`,
		v.ID, v.Version, v.Name, v.Code, v.ProductIDs, v.Discount, v.Conditions, v.TotalLimit, v.OncePerUser,
		v.StartsAt, v.EndsAt, v.Status).Scan(&v.Used, &v.Version, &v.CreatedAt, &v.UpdatedAt)
	if platformpg.UniqueViolation(err) == "uk_promotions_code" {
		return domain.ErrPromotionCodeTaken
	}
	if errors.Is(err, pgx.ErrNoRows) {
		var exists bool
		if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM promotions WHERE id = $1)`, v.ID).Scan(&exists); err != nil {
			return fmt.Errorf("postgres: update promotion: %w", err)
		}
		if exists {
			return domain.ErrPromotionConflict
		}
		return domain.ErrPromotionNotFound
	}
	if err != nil {
		return fmt.Errorf("postgres: update promotion: %w", err)
	}
	return nil
}

func (r *PromotionRepository) list(ctx context.Context, query string, args ...any) ([]*domain.Promotion, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+promotionColumns+` FROM promotions `+query, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: list promotions: %w", err)
	}
	out, err := pgx.CollectRows(rows, scanPromotion)
	if err != nil {
		return nil, fmt.Errorf("postgres: list promotions: %w", err)
	}
	return out, nil
}

func (r *PromotionRepository) one(ctx context.Context, query string, args ...any) (*domain.Promotion, error) {
	out, err := r.list(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, domain.ErrPromotionNotFound
	}
	return out[0], nil
}

func (r *PromotionRepository) GetPromotion(ctx context.Context, id string) (*domain.Promotion, error) {
	return r.one(ctx, `WHERE id = $1`, id)
}

func (r *PromotionRepository) PromotionByCode(ctx context.Context, code string) (*domain.Promotion, error) {
	if code == "" {
		return nil, domain.ErrPromotionNotFound
	}
	return r.one(ctx, `WHERE code = $1`, code)
}

func (r *PromotionRepository) AutoPromotions(ctx context.Context) ([]*domain.Promotion, error) {
	return r.list(ctx, `WHERE status = 'active' AND code = '' ORDER BY created_at, id`)
}

func (r *PromotionRepository) AllPromotions(ctx context.Context) ([]*domain.Promotion, error) {
	return r.list(ctx, `ORDER BY created_at, id`)
}

func (r *PromotionRepository) ListPromotions(ctx context.Context, f domain.PromotionFilter, p page.Request) (page.Result[*domain.Promotion], error) {
	var w platformpg.Where
	w.In("status", enumStrings(f.Status))
	if f.ProductID != "" {
		w.Has("product_ids", f.ProductID)
	}
	if f.HasCode != nil {
		if *f.HasCode {
			w.Gt("code", "")
		} else {
			w.Eq("code", "")
		}
	}
	return platformpg.ListPage(ctx, r.handle.Resolve(ctx), "promotions", promotionColumns, w, page.Sort{Field: "created_at", Desc: true}, p, scanPromotion)
}

func (r *PromotionRepository) UsedPromotions(ctx context.Context, userID string) ([]string, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT DISTINCT promotion_id::text FROM promotion_redemptions WHERE user_id = $1 AND status <> 'released' ORDER BY 1`, userID)
	if err != nil {
		return nil, fmt.Errorf("postgres: used promotions: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("postgres: used promotions: %w", err)
	}
	return out, nil
}

func (r *PromotionRepository) ReservePromotion(ctx context.Context, v *domain.Redemption, totalLimit int64) error {
	if err := requireTx(ctx, r.handle); err != nil {
		return err
	}
	q := r.handle.Resolve(ctx)
	// 名额判断写在条件更新里：并发预占时行锁让后来的看到前一个加上的次数。
	tag, err := q.Exec(ctx, `
		UPDATE promotions SET used = used + 1, updated_at = now() WHERE id = $1 AND ($2::bigint = 0 OR used < $2)`, v.PromotionID, totalLimit)
	if err != nil {
		return fmt.Errorf("postgres: reserve promotion: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPromotionExhausted
	}
	err = q.QueryRow(ctx, `
		INSERT INTO promotion_redemptions (order_id, promotion_id, user_id, once_per_user, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, now(), now()) RETURNING created_at`,
		v.OrderID, v.PromotionID, v.UserID, v.OncePerUser, v.Status).Scan(&v.CreatedAt)
	if platformpg.UniqueViolation(err) == "uk_promotion_redemptions_promotion_id_user_id" {
		return domain.ErrPromotionUsed
	}
	if err != nil {
		return fmt.Errorf("postgres: reserve promotion: %w", err)
	}
	return nil
}

func (r *PromotionRepository) ReleaseRedemption(ctx context.Context, orderID string) error {
	if err := requireTx(ctx, r.handle); err != nil {
		return err
	}
	q := r.handle.Resolve(ctx)
	promotionID, err := r.lockPromotionOf(ctx, orderID)
	if promotionID == "" || err != nil {
		return err
	}
	tag, err := q.Exec(ctx, `
		UPDATE promotion_redemptions SET status = 'released', updated_at = now() WHERE order_id = $1 AND status = 'reserved'`, orderID)
	if err != nil {
		return fmt.Errorf("postgres: release redemption: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	if _, err := q.Exec(ctx, `UPDATE promotions SET used = used - 1, updated_at = now() WHERE id = $1`, promotionID); err != nil {
		return fmt.Errorf("postgres: release redemption: %w", err)
	}
	return nil
}

// lockPromotionOf 锁住订单占用的那个优惠的行，返回优惠 ID；订单没有占用优惠时返回空串。优惠相关的写入都先锁优惠行、再碰
// promotion_redemptions（与 ReservePromotion 同序），否则释放、核销与同一用户预占同一优惠交错时会互相等待（死锁）。
func (r *PromotionRepository) lockPromotionOf(ctx context.Context, orderID string) (string, error) {
	var promotionID string
	err := r.handle.Resolve(ctx).QueryRow(ctx, `
		SELECT p.id::text FROM promotions p JOIN promotion_redemptions pr ON pr.promotion_id = p.id
		WHERE pr.order_id = $1 FOR UPDATE OF p`, orderID).Scan(&promotionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("postgres: lock promotion of order %s: %w", orderID, err)
	}
	return promotionID, nil
}

func (r *PromotionRepository) ConsumeRedemption(ctx context.Context, orderID string) (*domain.Redemption, error) {
	if err := requireTx(ctx, r.handle); err != nil {
		return nil, err
	}
	q := r.handle.Resolve(ctx)
	if _, err := r.lockPromotionOf(ctx, orderID); err != nil {
		return nil, err
	}
	v := domain.Redemption{OrderID: orderID}
	err := q.QueryRow(ctx, `
		SELECT promotion_id::text, user_id::text, once_per_user, status, created_at FROM promotion_redemptions
		WHERE order_id = $1 FOR UPDATE`,
		orderID).Scan(&v.PromotionID, &v.UserID, &v.OncePerUser, &v.Status, &v.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && v.Status == domain.RedemptionConsumed {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: consume redemption: %w", err)
	}
	if v.Status == domain.RedemptionReleased {
		// 唯一冲突会让整个事务失败，先查：这个用户已经在别的订单上占用了每人一次的优惠时不再核销。
		if v.OncePerUser {
			var taken bool
			if err := q.QueryRow(ctx, `
				SELECT EXISTS(SELECT 1 FROM promotion_redemptions WHERE promotion_id = $1 AND user_id = $2 AND once_per_user
					AND status <> 'released' AND order_id <> $3)`, v.PromotionID, v.UserID, orderID).Scan(&taken); err != nil {
				return nil, fmt.Errorf("postgres: consume redemption: %w", err)
			}
			if taken {
				return nil, nil
			}
		}
		if _, err := q.Exec(ctx, `UPDATE promotions SET used = used + 1, updated_at = now() WHERE id = $1`, v.PromotionID); err != nil {
			return nil, fmt.Errorf("postgres: consume redemption: %w", err)
		}
	}
	if _, err := q.Exec(ctx, `
		UPDATE promotion_redemptions SET status = 'consumed', updated_at = now() WHERE order_id = $1`, orderID); err != nil {
		return nil, fmt.Errorf("postgres: consume redemption: %w", err)
	}
	v.Status = domain.RedemptionConsumed
	return &v, nil
}
