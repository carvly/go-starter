package domain

import (
	"context"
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

// OrderDetail 是后台订单详情；全部读取不加锁、不开事务，不复用收回时使用的 FOR UPDATE 查询。
type OrderDetail struct {
	Order         *Order
	Segments      []*Segment
	Allowances    []*Allowance
	Buckets       []*Bucket
	Refunds       []*Refund
	Upgrades      []OrderUpgrade
	Dependents    []OrderUpgrade
	Issues        []*Issue
	Notifications []*ChannelNotification
	ReclaimLogs   []*ReclaimLog
}

type RefundDetail struct {
	Refund      *Refund
	ReclaimLogs []*ReclaimLog
}

func (s *Service) ReclaimLogsBySource(ctx context.Context, sourceType SourceType, sourceID string) ([]*ReclaimLog, error) {
	return s.reclaims.ReclaimLogsBySource(ctx, sourceType, sourceID)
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
	if d.Segments, err = s.entitlements.SegmentsBySource(ctx, SourceOrder, id); err != nil {
		return nil, err
	}
	if d.Allowances, err = s.quota.ReadAllowancesBySource(ctx, SourceOrder, id); err != nil {
		return nil, err
	}
	if d.Buckets, err = s.quota.ReadBucketsBySources(ctx, SourceOrder, []string{id}); err != nil {
		return nil, err
	}
	if len(d.Allowances) > 0 {
		ids := make([]string, 0, len(d.Allowances))
		for _, a := range d.Allowances {
			ids = append(ids, a.ID)
		}
		periodic, err := s.quota.ReadBucketsBySources(ctx, SourceAllowance, ids)
		if err != nil {
			return nil, err
		}
		d.Buckets = append(d.Buckets, periodic...)
	}
	if d.Refunds, err = s.refunds.RefundsByOrder(ctx, id); err != nil {
		return nil, err
	}
	if d.Upgrades, err = s.orders.Upgrades(ctx, id); err != nil {
		return nil, err
	}
	if d.Dependents, err = s.orders.DependentsByOrder(ctx, id); err != nil {
		return nil, err
	}
	if d.Issues, err = s.issues.IssuesByOrder(ctx, id); err != nil {
		return nil, err
	}
	if d.Notifications, err = s.notifications.NotificationsByOrder(ctx, o.Number()); err != nil {
		return nil, err
	}
	if d.ReclaimLogs, err = s.reclaims.ReclaimLogsBySource(ctx, SourceOrder, id); err != nil {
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
	logs, err := s.reclaims.ReclaimLogsByCause(ctx, "refund", id)
	if err != nil {
		return nil, err
	}
	return &RefundDetail{Refund: r, ReclaimLogs: logs}, nil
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
