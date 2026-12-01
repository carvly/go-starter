package domain

import "context"

// 供 domain_test 包直接测商品的规范化和校验。
func (p *Product) Normalize()      { p.normalize() }
func (p *Product) Validate() error { return p.validate() }

// ConfirmQueried 入账查单查到的支付（模拟查单读到 pending 之后订单被另一笔交易支付的竞态）。
func (s *Service) ConfirmQueried(ctx context.Context, o *Order, r PaymentResult) error {
	return s.confirmQueried(ctx, o, r)
}

// Reclaim 在一个事务里按退款收回订单发放的权益；退款单接入之前，测试直接用它驱动收回。
func (s *Service) Reclaim(ctx context.Context, orderID string, r Reclaim) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
		o, err := s.orders.Lock(ctx, orderID)
		if err != nil {
			return err
		}
		return s.reclaim(ctx, o, r, newID())
	})
}
