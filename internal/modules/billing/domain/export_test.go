package domain

import (
	"context"
)

// 供 domain_test 包直接测商品的规范化和校验。
func (p *Product) Normalize()      { p.normalize() }
func (p *Product) Validate() error { return p.validate() }

// ConfirmQueried 入账查单查到的支付（模拟查单读到 pending 之后订单被另一笔交易支付的竞态）。
func (s *Service) ConfirmQueried(ctx context.Context, o *Order, r PaymentResult) error {
	return s.confirmQueried(ctx, o, r)
}

// ReclaimOrder 在一个事务里按一次成功的退款（这次退 amount、退款前还没退 outstanding）处理订单的时长；测试不经渠道退款时用它
// 驱动收回。
func (s *Service) ReclaimOrder(ctx context.Context, orderID string, amount, outstanding int64) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
		o, err := s.orders.Get(ctx, orderID)
		if err != nil {
			return err
		}
		if err := s.memberships.LockUser(ctx, o.UserID); err != nil {
			return err
		}
		return s.reclaim(ctx, o, &Refund{ID: newID(), OrderID: o.ID, AmountCents: amount}, outstanding)
	})
}

// Rearrange 在一个事务里先锁用户再重排（测试检查重排的幂等）。
func (s *Service) Rearrange(ctx context.Context, userID string) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
		if err := s.memberships.LockUser(ctx, userID); err != nil {
			return err
		}
		_, err := s.rearrange(ctx, userID, s.now(), cause{Cause: CauseExpiry})
		return err
	})
}
