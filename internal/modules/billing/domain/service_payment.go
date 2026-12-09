package domain

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// 查单、关单与渠道通知：到账以渠道为准（通知或查单），本地状态向渠道现在的状态对齐，所以同一笔支付不管从哪条路径先到、
// 到几次，都只入账一次（ConfirmPayment 幂等）。渠道调用都在事务外。

const (
	// NotificationOrphanTimeout 是通知找不到订单时重试多久：超过后记为 failed 人工处理。处理通知的任务的重试次数要让
	// 退避覆盖这段时间（jobs 的测试按 river 的默认退避检查）。
	NotificationOrphanTimeout = 24 * time.Hour
	// notificationRetention 是处理完的通知保留多久。
	notificationRetention = 180 * 24 * time.Hour
)

// orderCheckout 返回订单所在渠道的支付能力。渠道没有启用（凭证已撤下）时返回 nil，查不了单也关不了单；订单只会建在
// Checkout 渠道上，不是就是数据或代码有误。
func (s *Service) orderCheckout(o *Order) (Checkout, error) {
	ch, ok := s.channels.enabledChannel(o.Channel)
	if !ok {
		return nil, nil
	}
	if _, ok := ch.(Store); ok {
		return nil, nil
	}
	c, ok := ch.(Checkout)
	if !ok {
		return nil, fmt.Errorf("billing: order %s is on channel %s, which cannot query payments", o.ID, o.Channel)
	}
	return c, nil
}

// ChannelCallError 是调用渠道（查单、关单）失败：渠道暂时不可用或拒绝了请求，与本地的数据库、事务错误区分开。取消订单据此
// 判断"无法保证旧订单付不了"（返回待支付），而不是把本地故障也当成渠道暂时不可用。
type ChannelCallError struct{ Err error }

func (e *ChannelCallError) Error() string { return "billing: channel call failed: " + e.Err.Error() }
func (e *ChannelCallError) Unwrap() error { return e.Err }

// queryPayment 向渠道查单，是查单的唯一入口：渠道报"已支付"却没给支付结果时按错误处理，调用方只需要看 State。
func queryPayment(ctx context.Context, c Checkout, o *Order) (PaymentStatus, error) {
	st, err := c.QueryPayment(ctx, paymentQuery(o))
	if err != nil {
		return PaymentStatus{}, &ChannelCallError{Err: err}
	}
	if st.State == PaymentPaid && st.Result == nil {
		return PaymentStatus{}, &ChannelCallError{Err: fmt.Errorf("channel %s reports order %s paid without a payment result", o.Channel, o.ID)}
	}
	return st, nil
}

func paymentQuery(o *Order) PaymentQuery {
	return PaymentQuery{OrderID: o.ID, OrderNumber: o.Number(), ChannelApp: o.ChannelApp}
}

// SyncOrder 对 pending 或 closed 订单查一次单，已支付就入账。关单后收到的支付也按现有入账规则处理。
func (s *Service) SyncOrder(ctx context.Context, orderID string) error {
	o, err := s.orders.Get(ctx, orderID)
	if err != nil {
		return err
	}
	if o.Status != OrderPending && o.Status != OrderClosed {
		return nil
	}
	c, err := s.orderCheckout(o)
	if err != nil || c == nil {
		return err
	}
	_, err = s.alignPayment(ctx, c, o)
	return err
}

// alignPayment 查一次单，渠道说已支付就入账（支付与订单不符、重复支付时记待处理，不入账）。返回查单结果，调用方据此决定
// 要不要关单，不用再查一次；要知道是否真的入账了，重新读取本地订单。
func (s *Service) alignPayment(ctx context.Context, c Checkout, o *Order) (PaymentStatus, error) {
	st, err := queryPayment(ctx, c, o)
	if err != nil || st.State != PaymentPaid {
		return st, err
	}
	return st, s.confirmQueried(ctx, o, *st.Result)
}

// confirmQueried 入账查单查到的支付。支付与订单不符、订单已被另一笔交易支付时不入账，记一条待处理后返回 nil：重新查单
// 也不会变好，不让查单任务和关单扫描一直重试；重复支付的那笔要退款，不能因为下一次查单看到订单已付而悄悄消失。
func (s *Service) confirmQueried(ctx context.Context, o *Order, r PaymentResult) error {
	err := s.ConfirmPayment(ctx, o.Channel, o.ID, r)
	kind := paymentIssueKind(err)
	if kind == "" {
		return err
	}
	return s.uow.Run(ctx, func(ctx context.Context) error {
		return s.recordIssue(ctx, &Issue{
			Kind: kind, DedupeKey: string(kind) + ":" + o.ID + ":" + r.ChannelTxnID, UserID: o.UserID, OrderID: o.ID,
			Detail: err.Error(),
		})
	})
}

// paymentIssueKind 是入账错误对应的待处理种类：重复支付要退款，其余不符的要核对；不是这两类时返回空串。
func paymentIssueKind(err error) IssueKind {
	switch {
	case errors.Is(err, ErrPaidByAnotherTransaction):
		return IssueDuplicatePayment
	case errors.Is(err, ErrPaymentMismatch), errors.Is(err, ErrChannelTxnTaken):
		return IssuePaymentMismatch
	}
	return ""
}

// CloseExpiredOrders 处理过期的 pending 订单，由定时任务调用：先查单，已支付就入账；渠道里待支付的先在渠道关单（关单后
// 用户不能再付），再把订单改为 closed；关单失败的留给下一轮重新查单。渠道没有启用的（凭证已撤下）只关本地订单。每个订单
// 单独处理，按 sweep 的做法跳过失败的订单。返回成功处理的订单数。
func (s *Service) CloseExpiredOrders(ctx context.Context) (int, error) {
	due, err := s.orders.DueOrders(ctx, s.now(), dueBatch)
	if err != nil {
		return 0, err
	}
	return sweep(ctx, due, func(ctx context.Context, o *Order) error {
		err := s.closeExpired(ctx, o)
		if err != nil {
			s.log().ErrorContext(ctx, "billing: close expired order failed", slog.String("order_id", o.ID),
				slog.String("channel", o.Channel), slog.Any("error", err))
		}
		return err
	})
}

func (s *Service) closeExpired(ctx context.Context, o *Order) error {
	c, err := s.orderCheckout(o)
	if err != nil {
		return err
	}
	if c == nil {
		s.log().WarnContext(ctx, "billing: closing order of a disabled channel locally", slog.String("order_id", o.ID), slog.String("channel", o.Channel))
		return s.closeLocally(ctx, o)
	}
	st, err := s.alignPayment(ctx, c, o)
	if err != nil {
		return err
	}
	if st.State != PaymentPaid {
		if err := closeAtChannel(ctx, c, o, st); err != nil {
			return err
		}
	}
	// 渠道说已支付时也关：入账成功的订单已经是 paid，closeLocally 对它不生效；支付不符（已记待处理）的过期订单关掉并释放
	// 优惠，不再被每一轮扫描取出来查单。
	return s.closeLocally(ctx, o)
}

// CancelOrder 是用户放弃自己的一笔待支付订单（前台）。只有确定这笔订单再也付不了款时才关单并释放它占用的优惠，而"确定"
// 只来自渠道的事实或过期：渠道关单成功、渠道里已关闭、订单已过期（与关单扫描相同）。不看本地快照（如还没有调起参数）：
// 并发的下单请求随时可能写入参数并交给客户端，按快照关单会让用户付一笔优惠已释放的订单。渠道里"没有这笔订单"也不算——
// 支付宝在用户输入密码前查单就是没有，交易仍可能在过期前创建并支付；渠道不能关单、商店订单、渠道已停用同理。这些情况订单
// 保持 pending，到期后由关单扫描处理，以免同一个"每人一次"的优惠被用两次。
//
// 返回处理后重新读取的订单：closed、paid（查单发现已支付并入账）或 pending。调用渠道失败按"无法保证"处理，只记日志、
// 返回 pending；本地错误原样返回。别人的订单按不存在处理。
func (s *Service) CancelOrder(ctx context.Context, userID, id string) (*Order, error) {
	o, err := s.orders.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if o.UserID != userID {
		return nil, ErrOrderNotFound
	}
	if o.Status == OrderPending {
		err := s.cancel(ctx, o)
		var channelErr *ChannelCallError
		switch {
		case errors.As(err, &channelErr):
			s.log().WarnContext(ctx, "billing: cancel order kept pending, channel call failed", slog.String("order_id", o.ID),
				slog.String("channel", o.Channel), slog.Any("error", err))
		case err != nil:
			return nil, err
		}
		if o, err = s.orders.Get(ctx, id); err != nil {
			return nil, err
		}
	}
	return s.forClient(o), nil
}

func (s *Service) cancel(ctx context.Context, o *Order) error {
	if !s.now().Before(o.ExpiresAt) {
		return s.closeExpired(ctx, o)
	}
	c, err := s.orderCheckout(o)
	if err != nil || c == nil {
		return err
	}
	st, err := s.alignPayment(ctx, c, o)
	if err != nil {
		return err
	}
	switch st.State {
	case PaymentClosed:
		return s.closeLocally(ctx, o)
	case PaymentPending:
		closer, ok := c.(Closer)
		if !ok {
			return nil
		}
		if err := closer.ClosePayment(ctx, paymentQuery(o)); err != nil {
			// 关单失败可能是查单和关单之间用户付了款：再查一次，已支付的入账，已关闭的收尾，其余保持 pending。
			s.log().WarnContext(ctx, "billing: close payment on cancel failed, querying again", slog.String("order_id", o.ID), slog.Any("error", err))
			again, err := s.alignPayment(ctx, c, o)
			if err != nil || again.State != PaymentClosed {
				return err
			}
		}
		return s.closeLocally(ctx, o)
	}
	return nil
}

// closeAtChannel 按已有的查单结果，渠道里待支付且渠道能关单时在渠道关单（关单后用户不能再付）；渠道里没有这笔订单或已经
// 关闭的不用关。关单失败（包括查单和关单之间用户恰好付了款）返回错误。
func closeAtChannel(ctx context.Context, c Checkout, o *Order, st PaymentStatus) error {
	closer, ok := c.(Closer)
	if !ok || st.State != PaymentPending {
		return nil
	}
	if err := closer.ClosePayment(ctx, paymentQuery(o)); err != nil {
		return &ChannelCallError{Err: err}
	}
	return nil
}

// closeLocally 把仍是 pending 的订单改为 closed，并在同一事务释放它占用的优惠；订单已经不是 pending（已入账、已关闭）时
// 什么也不做，所以与入账、另一次关单并发时优惠只释放一次。调用方负责先确认这笔订单再也付不了款。
func (s *Service) closeLocally(ctx context.Context, o *Order) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
		closed, err := s.orders.MarkClosed(ctx, o.ID, s.now())
		if err != nil || !closed || o.PromotionID == "" {
			return err
		}
		return s.promotions.ReleaseRedemption(ctx, o.ID)
	})
}

// ReceiveNotification 接收一条渠道通知：验签、解密、归一化后写进收件箱并入队，再按渠道要求应答。验签失败不落库；
// 落库失败应答失败，由渠道重发。同一条通知重复到达只入库一次。渠道没有启用或不发通知时返回 ErrUnknownChannel，
// 其它情况都返回渠道要求的应答。
func (s *Service) ReceiveNotification(ctx context.Context, channel string, raw RawNotification) (NotificationAck, error) {
	ch, ok := s.channels.enabledChannel(channel)
	if !ok {
		return NotificationAck{}, ErrUnknownChannel
	}
	parser, ok := ch.(NotificationParser)
	if !ok {
		return NotificationAck{}, ErrUnknownChannel
	}
	n, err := parser.ParseNotification(ctx, raw)
	if err != nil {
		s.log().WarnContext(ctx, "billing: rejected channel notification", slog.String("channel", channel), slog.Any("error", err))
		return parser.Ack(false), nil
	}
	ev := &ChannelNotification{ID: newID(), Channel: channel, Notification: *n, Status: NotificationPending, ReceivedAt: s.now()}
	err = s.uow.Run(ctx, func(ctx context.Context) error {
		inserted, err := s.notifications.InsertNotification(ctx, ev)
		if err != nil || !inserted {
			return err
		}
		return s.publisher.EnqueueChannelNotification(ctx, ev.ID)
	})
	if err != nil {
		s.log().ErrorContext(ctx, "billing: store channel notification failed", slog.String("channel", channel), slog.Any("error", err))
		return parser.Ack(false), nil
	}
	return parser.Ack(true), nil
}

// HandleChannelNotification 处理收件箱里的一条通知，由队列调用：支付成功的通知入账，其它状态什么也不做。入账和通知的状态在
// 同一个事务里提交。渠道、金额不符或重复支付记为 failed 人工处理；找不到订单时返回错误交给队列重试，超过
// NotificationOrphanTimeout 记为 failed。收件箱里没有这条通知（已清理）时什么也不做。
func (s *Service) HandleChannelNotification(ctx context.Context, id string) error {
	n, err := s.notifications.GetNotification(ctx, id)
	if errors.Is(err, ErrChannelNotificationNotFound) {
		return nil
	}
	if err != nil || n.Status != NotificationPending {
		return err
	}
	if n.Notification.Type != "" || n.Notification.StoreEvent != nil {
		return s.handleStoreNotification(ctx, n)
	}
	return s.uow.Run(ctx, func(ctx context.Context) error {
		n, err := s.notifications.LockNotification(ctx, id)
		if errors.Is(err, ErrChannelNotificationNotFound) {
			return nil
		}
		if err != nil || n.Status != NotificationPending {
			return err
		}
		reason, kind, err := s.applyNotification(ctx, n)
		if err != nil {
			return err
		}
		if reason != "" {
			return s.failNotification(ctx, n, kind, reason)
		}
		return s.notifications.FinishNotification(ctx, n.ID, NotificationDone, "", s.now())
	})
}

// FailChannelNotification 把还没处理完的通知记为 failed，reason 是最后一次处理的错误。队列重试用完时调用：每条通知最终
// 一定落到 done 或 failed，failed 的进人工处理。
func (s *Service) FailChannelNotification(ctx context.Context, id, reason string) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
		n, err := s.notifications.LockNotification(ctx, id)
		if errors.Is(err, ErrChannelNotificationNotFound) {
			return nil
		}
		if err != nil || n.Status != NotificationPending {
			return err
		}
		return s.failNotification(ctx, n, IssueNotificationFailed, reason)
	})
}

// failNotification 把通知记为 failed，同时记一条待处理（后台从待处理列表处理，不用另看收件箱）。kind 是待处理的种类：
// 重复支付记为 duplicate_payment（要退款），其余记为 notification_failed。
func (s *Service) failNotification(ctx context.Context, n *ChannelNotification, kind IssueKind, reason string) error {
	issue := &Issue{
		Kind: kind, DedupeKey: string(kind) + ":" + n.ID, NotificationID: n.ID,
		Detail: n.Channel + " notification " + n.Notification.NotificationID + ": " + reason,
	}
	if id, ok := ParseOrderNumber(n.Notification.OrderNumber); ok {
		issue.OrderID = id
	}
	if err := s.recordIssue(ctx, issue); err != nil {
		return err
	}
	return s.notifications.FinishNotification(ctx, n.ID, NotificationFailed, reason, s.now())
}

// applyNotification 把通知对齐到本地状态。返回非空的 reason 表示需要人工处理（kind 是待处理的种类）；返回错误表示稍后重试。
func (s *Service) applyNotification(ctx context.Context, ev *ChannelNotification) (string, IssueKind, error) {
	n := ev.Notification
	if n.RefundNumber != "" {
		reason, err := s.applyRefundNotification(ctx, ev)
		return reason, IssueNotificationFailed, err
	}
	if n.Payment == nil {
		return "", "", nil
	}
	orderID, ok := ParseOrderNumber(n.OrderNumber)
	if !ok {
		return "order number " + n.OrderNumber + " is malformed", IssueNotificationFailed, nil
	}
	err := s.ConfirmPayment(ctx, ev.Channel, orderID, *n.Payment)
	switch {
	case err == nil:
		return "", "", nil
	case errors.Is(err, ErrOrderNotFound):
		if s.now().Sub(ev.ReceivedAt) < NotificationOrphanTimeout {
			return "", "", err
		}
		return "order " + n.OrderNumber + " not found", IssueNotificationFailed, nil
	case errors.Is(err, ErrPaidByAnotherTransaction):
		return err.Error(), IssueDuplicatePayment, nil
	case errors.Is(err, ErrPaymentMismatch), errors.Is(err, ErrChannelTxnTaken):
		return err.Error(), IssueNotificationFailed, nil
	}
	return "", "", err
}

// applyRefundNotification 把退款通知对齐到退款单：通知里有验过签的退款状态时直接对齐（与通知状态同一事务），没有时入队
// 向渠道查询。找不到退款单时按找不到订单的方式重试，超时记为 failed。
func (s *Service) applyRefundNotification(ctx context.Context, ev *ChannelNotification) (string, error) {
	n := ev.Notification
	id, ok := ParseOrderNumber(n.RefundNumber)
	if !ok {
		return "refund number " + n.RefundNumber + " is malformed", nil
	}
	r, err := s.refunds.GetRefund(ctx, id)
	switch {
	case errors.Is(err, ErrRefundNotFound):
		if s.now().Sub(ev.ReceivedAt) < NotificationOrphanTimeout {
			return "", err
		}
		return "refund " + n.RefundNumber + " not found", nil
	case err != nil:
		return "", err
	case r.Channel != ev.Channel:
		return "refund " + n.RefundNumber + " belongs to channel " + r.Channel, nil
	case n.Refund == nil:
		return "", s.publisher.EnqueueRefund(ctx, r.ID)
	}
	return "", s.applyRefund(ctx, r.ID, *n.Refund)
}

// PurgeChannelNotifications 删除处理完超过 notificationRetention 的通知，由每日清理任务调用。返回删除的条数。
func (s *Service) PurgeChannelNotifications(ctx context.Context) (int, error) {
	before, n := s.now().Add(-notificationRetention), 0
	for {
		k, err := s.notifications.PurgeNotifications(ctx, before, dueBatch)
		n += k
		if err != nil || k < dueBatch {
			return n, err
		}
	}
}
