package domain

import (
	"context"
	"errors"
	"time"

	"app.local/internal/kit/page"
)

// OrderFilter 是后台订单列表的筛选；订单号和渠道交易号都是精确匹配。
type OrderFilter struct {
	UserID        string
	OrderNumber   string
	OrderID       string
	ChannelTxnID  string
	Status        []OrderStatus
	Kind          []OrderKind
	Channel       []string
	ProductID     string
	CreatedAtFrom *time.Time
	CreatedAtTo   *time.Time
}

var OrderSortFields = []string{"created_at", "amount_cents"}

type RefundFilter struct {
	UserID        string
	OrderID       string
	Status        []RefundStatus
	Channel       []string
	CreatedAtFrom *time.Time
	CreatedAtTo   *time.Time
}

var RefundSortFields = []string{"created_at", "amount_cents"}

type IssueFilter struct {
	Kind   []IssueKind
	Status []IssueStatus
}

type NotificationFilter struct {
	Channel     []string
	Status      []NotificationStatus
	OrderNumber string
	Stuck       bool
	StuckBefore time.Time
}

// OrderDetail 是后台订单详情；全部读取不加锁、不开事务。Term 是这笔订单的会员卡时长（订阅订单、没有发放的订单没有），
// Segments 是它放在时间线上的时段，Changes 是它的变动记录。
type OrderDetail struct {
	Order *Order
	Term  *Term
	// TermRemaining 是这笔订单的时长现在还剩多少（由时段推导，见 remainingOf）；没开始过的为空。
	TermRemaining *time.Duration
	Segments      []*Segment
	Refunds       []*Refund
	Issues        []*Issue
	Notifications []*ChannelNotification
	Changes       []*MembershipChange
}

type RefundDetail struct {
	Refund  *Refund
	Changes []*MembershipChange
}

func (s *Service) ListOrders(ctx context.Context, f OrderFilter, sort page.Sort, p page.Request) (page.Result[*Order], error) {
	if f.OrderNumber != "" {
		id, ok := ParseOrderNumber(f.OrderNumber)
		if !ok {
			return page.Result[*Order]{Items: []*Order{}}, nil
		}
		f.OrderID = id
	}
	return s.orders.ListOrders(ctx, f, sort, p)
}

func (s *Service) OrderDetail(ctx context.Context, id string) (*OrderDetail, error) {
	o, err := s.orders.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	d := &OrderDetail{Order: o}
	if d.Term, err = s.memberships.TermBySource(ctx, SourceOrder, id); err != nil && !errors.Is(err, ErrTermNotFound) {
		return nil, err
	}
	if d.Segments, err = s.memberships.SegmentsBySource(ctx, SourceOrder, id); err != nil {
		return nil, err
	}
	if d.Term != nil {
		if d.TermRemaining, err = remainingOf(d.Term, d.Segments, s.now(), s.cfg.Location); err != nil {
			return nil, err
		}
	}
	if d.Refunds, err = s.refunds.RefundsByOrder(ctx, id); err != nil {
		return nil, err
	}
	if d.Issues, err = s.issues.IssuesByOrder(ctx, id); err != nil {
		return nil, err
	}
	if d.Notifications, err = s.notifications.NotificationsByOrder(ctx, o.Number()); err != nil {
		return nil, err
	}
	if d.Changes, err = s.memberships.ChangesBySource(ctx, SourceOrder, id); err != nil {
		return nil, err
	}
	return d, nil
}

func (s *Service) RequestOrderSync(ctx context.Context, id string) error {
	if _, err := s.orders.Get(ctx, id); err != nil {
		return err
	}
	return s.uow.Run(ctx, func(ctx context.Context) error { return s.publisher.EnqueueOrderSync(ctx, id) })
}

func (s *Service) ListRefunds(ctx context.Context, f RefundFilter, sort page.Sort, p page.Request) (page.Result[*Refund], error) {
	return s.refunds.ListRefunds(ctx, f, sort, p)
}

func (s *Service) RefundDetail(ctx context.Context, id string) (*RefundDetail, error) {
	r, err := s.refunds.GetRefund(ctx, id)
	if err != nil {
		return nil, err
	}
	changes, err := s.memberships.ChangesByCause(ctx, CauseRefund, id)
	if err != nil {
		return nil, err
	}
	return &RefundDetail{Refund: r, Changes: changes}, nil
}

func (s *Service) SyncRefund(ctx context.Context, id string) error {
	r, err := s.refunds.GetRefund(ctx, id)
	if err != nil || !r.Status.open() {
		return err
	}
	return s.uow.Run(ctx, func(ctx context.Context) error { return s.publisher.EnqueueRefund(ctx, id) })
}

func (s *Service) PageIssues(ctx context.Context, f IssueFilter, p page.Request) (page.Result[*Issue], error) {
	return s.issues.PageIssues(ctx, f, p)
}

func (s *Service) ListNotifications(ctx context.Context, f NotificationFilter, p page.Request) (page.Result[*ChannelNotification], error) {
	if f.Stuck {
		f.Status = []NotificationStatus{NotificationPending}
		f.StuckBefore = s.now().Add(-time.Hour)
	}
	return s.notifications.ListNotifications(ctx, f, p)
}

func (s *Service) GetNotification(ctx context.Context, id string) (*ChannelNotification, error) {
	return s.notifications.GetNotification(ctx, id)
}

func (s *Service) RetryNotification(ctx context.Context, id string) error {
	return s.uow.Run(ctx, func(ctx context.Context) error {
		n, err := s.notifications.LockNotification(ctx, id)
		if err != nil {
			return err
		}
		switch {
		case n.Status == NotificationFailed:
			if err := s.notifications.RequeueNotification(ctx, id); err != nil {
				return err
			}
		case n.Status == NotificationPending && !n.ReceivedAt.After(s.now().Add(-time.Hour)):
		default:
			return ErrNotificationNotRetryable
		}
		return s.publisher.EnqueueChannelNotification(ctx, id)
	})
}
