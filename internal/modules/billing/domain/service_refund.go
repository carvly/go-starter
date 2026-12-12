package domain

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"app.local/internal/modules/billing/events"
)

// 退款：发起时在锁住订单的事务里建退款单、预留金额并入队；任务在事务外向渠道发起或查询（同一个退款单号，渠道按它去重），
// 结果对齐到退款单时锁住它，只从 pending、abnormal 变一次；成功的同一事务里累加订单的已退金额并收回权益（reclaim）。

// refundSyncAfter 是还没有结果的退款多久没变化后由定时任务再向渠道对齐一次。
const refundSyncAfter = 5 * time.Minute

// RefundInput 是员工发起退款的参数。
type RefundInput struct {
	OrderID string
	// AmountCents 为 0 时退全部可退余额。
	AmountCents int64
	// Reason 会发给渠道，出现在用户的退款消息里，不带内部细节。
	Reason string
	// Note 是员工填写的内部说明，不发给渠道。
	Note    string
	StaffID string
	// IdempotencyKey 是后台请求的 Idempotency-Key，同一订单内唯一：重复提交返回同一笔退款，不会退两次。
	IdempotencyKey string
}

// RefundOrder 由员工对一笔已支付的订单发起退款：锁住订单，按 (订单, Idempotency-Key) 去重，金额不超过可退余额（实付减去
// 已退和正在退的），建 pending 的退款单并入队向渠道发起。返回的退款单是 pending 的，结果由任务和渠道通知对齐。
func (s *Service) RefundOrder(ctx context.Context, in RefundInput) (*Refund, error) {
	if in.AmountCents < 0 {
		return nil, ErrRefundAmountInvalid
	}
	var out *Refund
	err := s.uow.Run(ctx, func(ctx context.Context) error {
		o, err := s.orders.Lock(ctx, in.OrderID)
		if err != nil {
			return err
		}
		existing, err := s.refunds.RefundByKey(ctx, o.ID, in.IdempotencyKey)
		switch {
		case err == nil:
			if in.AmountCents != 0 && existing.AmountCents != in.AmountCents || existing.Reason != in.Reason || existing.Note != in.Note {
				return ErrRefundKeyReused
			}
			out = existing
			return nil
		case !errors.Is(err, ErrRefundNotFound):
			return err
		}
		out, err = s.newRefund(ctx, o, in.AmountCents, RefundByStaff, in.StaffID, in.Reason, in.Note, in.IdempotencyKey)
		return err
	})
	return out, err
}

// newRefund 在已经锁住订单的事务里建退款单并入队。amount 为 0 时退全部可退余额。
func (s *Service) newRefund(ctx context.Context, o *Order, amount int64, by RefundInitiator, staffID, reason, note, key string) (*Refund, error) {
	if o.Status != OrderPaid || s.orderRefunder(o) == nil {
		return nil, ErrOrderNotRefundable
	}
	refundable, err := s.refundable(ctx, o)
	if err != nil {
		return nil, err
	}
	if amount == 0 {
		amount = refundable
	}
	if amount <= 0 || amount > refundable {
		return nil, ErrRefundExceedsRefundable
	}
	r := &Refund{
		ID: newID(), OrderID: o.ID, UserID: o.UserID, Channel: o.Channel, AmountCents: amount, Currency: o.Currency,
		Status: RefundPending, Initiator: by, StaffID: staffID, Reason: reason, Note: note, IdempotencyKey: key,
		AmountKnown: true, RevokesAccess: false,
	}
	if err := s.refunds.CreateRefund(ctx, r); err != nil {
		return nil, err
	}
	return r, s.publisher.EnqueueRefund(ctx, r.ID)
}

// refundable 是订单还能退多少：实付减去没有失败的退款（已退、正在退、异常的都占用）。
func (s *Service) refundable(ctx context.Context, o *Order) (int64, error) {
	rs, err := s.refunds.RefundsByOrder(ctx, o.ID)
	if err != nil {
		return 0, err
	}
	left := o.AmountCents
	for _, r := range rs {
		if r.Status.reserves() {
			left -= r.AmountCents
		}
	}
	return left, nil
}

// orderRefunder 返回订单所在渠道的退款能力；渠道没有启用或不能退款时返回 nil。
func (s *Service) orderRefunder(o *Order) Refunder {
	ch, ok := s.channels.enabledChannel(o.Channel)
	if !ok {
		return nil
	}
	r, _ := ch.(Refunder)
	return r
}

// startSystemRefund 由系统对订单发起退款（入账时已不满足购买资格），必须在已经锁住订单的事务里调用。key
// 由原因推出，同一个原因只退一次；金额截到可退余额。渠道不能退款时记一条待处理。
func (s *Service) startSystemRefund(ctx context.Context, o *Order, amount int64, key, reason string) error {
	if amount <= 0 {
		return nil
	}
	key = "system:" + key
	if _, err := s.refunds.RefundByKey(ctx, o.ID, key); err == nil || !errors.Is(err, ErrRefundNotFound) {
		return err
	}
	refundable, err := s.refundable(ctx, o)
	if err != nil {
		return err
	}
	amount = min(amount, refundable)
	if amount <= 0 {
		return nil
	}
	if s.orderRefunder(o) == nil {
		return s.recordIssue(ctx, &Issue{
			Kind: IssueRefundUnavailable, DedupeKey: string(IssueRefundUnavailable) + ":" + o.ID + ":" + key, UserID: o.UserID, OrderID: o.ID,
			Detail: fmt.Sprintf("need to refund %d %s (%s), but channel %s cannot refund or is disabled", amount, o.Currency, key, o.Channel),
		})
	}
	_, err = s.newRefund(ctx, o, amount, RefundBySystem, "", reason, "", key)
	return err
}

// ProcessRefund 向渠道发起或对齐一笔还没有结果的退款，由队列调用（发起后立即入队，定时任务和退款通知也会入队）。渠道调用
// 在事务外：先按退款单号查询，渠道里还没有（第一次，或上次发起的请求没有到达渠道）才发起。退款单号不变，渠道按它去重，
// 结果不确定时重试不会重复退款。渠道调用出错时返回错误交给队列重试。
func (s *Service) ProcessRefund(ctx context.Context, id string) error {
	r, err := s.refunds.GetRefund(ctx, id)
	if errors.Is(err, ErrRefundNotFound) {
		return nil
	}
	if err != nil || !r.Status.open() {
		return err
	}
	o, err := s.orders.Get(ctx, r.OrderID)
	if err != nil {
		return err
	}
	ch := s.orderRefunder(o)
	if ch == nil {
		return fmt.Errorf("billing: refund %s: channel %s cannot refund or is disabled", r.ID, o.Channel)
	}
	st, err := ch.QueryRefund(ctx, RefundQuery{RefundNumber: r.Number(), OrderNumber: o.Number(), ChannelApp: o.ChannelApp})
	if err != nil {
		return err
	}
	if st.State == ChannelRefundNotFound && r.Status == RefundPending {
		st, err = ch.CreateRefund(ctx, RefundRequest{
			RefundNumber: r.Number(), OrderNumber: o.Number(), ChannelApp: o.ChannelApp, ChannelTxnID: o.ChannelTxnID,
			AmountCents: r.AmountCents, TotalCents: o.AmountCents, Currency: r.Currency, Reason: r.Reason,
		})
		if err != nil {
			return err
		}
	}
	return s.uow.Run(ctx, func(ctx context.Context) error { return s.applyRefund(ctx, r.ID, st) })
}

// applyRefund 把渠道的退款结果对齐到退款单，必须在事务里调用。锁住退款单，只在 pending、abnormal 时变化：成功时累加
// 订单的已退金额、按退款收回权益（同一事务）；失败释放预留的金额；暂时退不了（商户余额不足）的保持 pending、占用金额，
// 由定时对齐用原单号重试；失败、暂时退不了、异常各记一条待处理。渠道确认的金额与退款单
// 不一致时不收回，记为异常人工处理。
func (s *Service) applyRefund(ctx context.Context, id string, st ChannelRefund) error {
	r, err := s.refunds.LockRefund(ctx, id)
	if err != nil {
		return err
	}
	if !r.Status.open() {
		return nil
	}
	before := *r
	if st.ChannelRefundID != "" {
		r.ChannelRefundID = st.ChannelRefundID
	}
	switch {
	case st.State == ChannelRefundSucceeded && st.AmountCents != 0 && st.AmountCents != r.AmountCents:
		r.Status, r.Failure = RefundAbnormal, fmt.Sprintf("channel reports refunded %d, expected %d", st.AmountCents, r.AmountCents)
		if err := s.refundIssue(ctx, r, IssueRefundAbnormal); err != nil {
			return err
		}
	case st.State == ChannelRefundSucceeded:
		// 锁的顺序统一是先用户、再订单：入账、收回都先锁用户，先锁订单再等用户锁会和它们互相等待。
		if err := s.memberships.LockUser(ctx, r.UserID); err != nil {
			return err
		}
		o, err := s.orders.Lock(ctx, r.OrderID)
		if err != nil {
			return err
		}
		outstanding := o.AmountCents - o.RefundedCents
		if err := s.orders.AddRefunded(ctx, o.ID, r.AmountCents); err != nil {
			return err
		}
		if err := s.reclaim(ctx, o, r, outstanding); err != nil {
			return err
		}
		at := s.now()
		if st.SucceededAt != nil {
			at = *st.SucceededAt
		}
		r.Status, r.Failure, r.SucceededAt = RefundSucceeded, "", &at
	case st.State == ChannelRefundBlocked:
		r.Failure = st.Reason
		if err := s.refundIssue(ctx, r, IssueRefundBlocked); err != nil {
			return err
		}
	case st.State == ChannelRefundFailed:
		r.Status, r.Failure = RefundFailed, st.Reason
		if err := s.refundIssue(ctx, r, IssueRefundFailed); err != nil {
			return err
		}
	case st.State == ChannelRefundAbnormal:
		r.Status, r.Failure = RefundAbnormal, st.Reason
		if err := s.refundIssue(ctx, r, IssueRefundAbnormal); err != nil {
			return err
		}
	}
	if *r == before {
		return nil
	}
	return s.refunds.SaveRefund(ctx, r)
}

// reportsChannelRefunds 报告渠道是否通知在渠道里发起的退款（ChannelRefundReporter）。
func (s *Service) reportsChannelRefunds(channel string) bool {
	ch, ok := s.channels.get(channel)
	if !ok {
		return false
	}
	_, ok = ch.(ChannelRefundReporter)
	return ok
}

// applyChannelRefund 记一笔在渠道里发起的退款（商户在渠道后台退款、用户向 Apple 申请退款），由退款通知在通知的事务里调用：
// 成功的退款新建一笔 initiator = channel、已成功的退款单，累加订单的已退金额并收回权益；不成功的只记日志（钱没有退出去）。
// 渠道退款单号只记一次（同一个单号重放时核对订单与金额）。订单还没有、或还没在本地入账（退款通知可能比入账先到：渠道里已经
// 退款的订单查单仍是"已支付"，之后照常入账发放）时返回错误交给队列重试，入账后再记账收回；超过 NotificationOrphanTimeout
// 仍对不上才记待处理。不是本渠道的、金额超过已成功退款之外的余额（不扣我方未完成退款的预留：钱已经退了），都不写退款单，
// 返回 reason 记待处理。
func (s *Service) applyChannelRefund(ctx context.Context, ev *ChannelNotification) (string, error) {
	n := ev.Notification
	cr := n.Refund
	if cr == nil || cr.ChannelRefundID == "" {
		return "channel refund notification has no channel refund id", nil
	}
	if cr.State != ChannelRefundSucceeded {
		s.log().InfoContext(ctx, "billing: channel-initiated refund not succeeded, nothing to record", slog.String("channel", ev.Channel),
			slog.String("channel_refund_id", cr.ChannelRefundID), slog.String("state", string(cr.State)), slog.String("reason", cr.Reason))
		return "", nil
	}
	desc := fmt.Sprintf("channel refund %s of %d on order %s", cr.ChannelRefundID, cr.AmountCents, n.OrderNumber)
	orderID, ok := ParseOrderNumber(n.OrderNumber)
	if !ok {
		return desc + ": order number is malformed", nil
	}
	// notYet 是订单还对不上（没有、或还没入账）：先重试，等入账；超时才记待处理。
	notYet := func(why string) (string, error) {
		if s.now().Sub(ev.ReceivedAt) < NotificationOrphanTimeout {
			return "", fmt.Errorf("billing: %s: %s, retrying until it is paid locally", desc, why)
		}
		return desc + ": " + why, nil
	}
	owner, err := s.orders.Get(ctx, orderID)
	if errors.Is(err, ErrOrderNotFound) {
		return notYet("order not found")
	}
	if err != nil {
		return "", err
	}
	// 锁的顺序统一是先用户、再订单（见 applyRefund）。
	if err := s.memberships.LockUser(ctx, owner.UserID); err != nil {
		return "", err
	}
	o, err := s.orders.Lock(ctx, orderID)
	if err != nil {
		return "", err
	}
	existing, err := s.refunds.RefundByChannelRefundID(ctx, ev.Channel, cr.ChannelRefundID)
	switch {
	case err == nil:
		if existing.OrderID != o.ID || existing.AmountCents != cr.AmountCents {
			return fmt.Sprintf("%s: already recorded as refund %s of %d on order %s", desc, existing.ID, existing.AmountCents,
				OrderNumber(existing.OrderID)), nil
		}
		return "", nil
	case !errors.Is(err, ErrRefundNotFound):
		return "", err
	}
	outstanding := o.AmountCents - o.RefundedCents
	switch {
	case o.Channel != ev.Channel:
		return desc + ": order belongs to channel " + o.Channel, nil
	case o.Status != OrderPaid:
		return notYet("order is " + string(o.Status))
	case cr.AmountCents <= 0 || cr.AmountCents > outstanding:
		return fmt.Sprintf("%s: amount is not within the %d not yet refunded", desc, outstanding), nil
	}
	at := s.now()
	if cr.SucceededAt != nil {
		at = *cr.SucceededAt
	}
	r := &Refund{
		ID: newID(), OrderID: o.ID, UserID: o.UserID, Channel: o.Channel, AmountCents: cr.AmountCents, Currency: o.Currency,
		Status: RefundSucceeded, Initiator: RefundByChannel, IdempotencyKey: "channel:" + cr.ChannelRefundID,
		ChannelRefundID: cr.ChannelRefundID, AmountKnown: true, SucceededAt: &at,
	}
	if err := s.refunds.CreateRefund(ctx, r); err != nil {
		return "", err
	}
	if err := s.orders.AddRefunded(ctx, o.ID, r.AmountCents); err != nil {
		return "", err
	}
	return "", s.reclaim(ctx, o, r, outstanding)
}

func (s *Service) refundIssue(ctx context.Context, r *Refund, kind IssueKind) error {
	return s.recordIssue(ctx, &Issue{
		Kind: kind, DedupeKey: string(kind) + ":" + r.ID, UserID: r.UserID, OrderID: r.OrderID, RefundID: r.ID,
		Detail: fmt.Sprintf("refund of %d %s on channel %s: %s", r.AmountCents, r.Currency, r.Channel, r.Failure),
	})
}

// SyncDueRefunds 对超过 refundSyncAfter 还没有结果（pending、abnormal）的退款入队对齐，由定时任务调用：发起的任务失败、
// 通知丢失或异常退款在渠道被人工处理后，都由它补上。返回入队的条数。
func (s *Service) SyncDueRefunds(ctx context.Context) (int, error) {
	ids, err := s.refunds.DueRefunds(ctx, s.now().Add(-refundSyncAfter), dueBatch)
	if err != nil {
		return 0, err
	}
	return sweep(ctx, ids, func(ctx context.Context, id string) error {
		err := s.uow.Run(ctx, func(ctx context.Context) error { return s.publisher.EnqueueRefund(ctx, id) })
		if err != nil {
			s.log().ErrorContext(ctx, "billing: enqueue refund sync failed", slog.String("refund_id", id), slog.Any("error", err))
		}
		return err
	})
}

// Refund 是一笔退款。
func (s *Service) Refund(ctx context.Context, id string) (*Refund, error) {
	return s.refunds.GetRefund(ctx, id)
}

// OrderRefunds 是订单的全部退款，按发起先后排序。
func (s *Service) OrderRefunds(ctx context.Context, orderID string) ([]*Refund, error) {
	return s.refunds.RefundsByOrder(ctx, orderID)
}

// recordIssue 记一条待处理，同一个 DedupeKey 只记一条。必须在产生问题的同一个事务里调用。
func (s *Service) recordIssue(ctx context.Context, v *Issue) error {
	v.ID, v.Status = newID(), IssueOpen
	inserted, err := s.issues.RecordIssue(ctx, v)
	if err != nil || !inserted {
		return err
	}
	s.log().ErrorContext(ctx, "billing: payment issue needs manual handling", slog.String("kind", string(v.Kind)),
		slog.String("order_id", v.OrderID), slog.String("refund_id", v.RefundID), slog.String("detail", v.Detail))
	return nil
}

// ResolveIssue 把一条待处理标记为已处理，写处理说明。
func (s *Service) ResolveIssue(ctx context.Context, id, staffID, resolution string) error {
	return s.issues.ResolveIssue(ctx, id, staffID, resolution, s.now())
}

// reclaim 按一次成功的退款处理订单的会员卡时长，规则固定：全额（这次退款之后已经退完）或渠道要求立即收回
// （RevokesAccess）时收回这笔订单的时长（截到现在，后面的接上）；部分退款只退钱，不动时长。outstanding 是这次退款之前还没退
// 的金额。必须在用户锁里、记下退款成功的同一事务里调用；订单没有时长（没发放、订阅订单）时什么也不做。
func (s *Service) reclaim(ctx context.Context, o *Order, r *Refund, outstanding int64) error {
	if r.AmountCents < outstanding && !r.RevokesAccess {
		return nil
	}
	return s.revokeTerm(ctx, SourceOrder, o.ID, s.now(), cause{Cause: CauseRefund, CauseID: r.ID, Reason: events.ReasonRefund})
}
