// Package domaintest 提供 billing 的内存 fake、夹具和 Repository 契约，供本模块和组合根的测试复用。
package domaintest

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/events"
)

// Store 是全部 billing Repository 的内存实现，共用一把锁。LockAccount、LockState、Lock 这类行锁在单 goroutine 的测试里
// 不需要模拟：并发语义由 Postgres 上的集成测试验证。
type Store struct {
	mu            sync.Mutex
	products      map[string]*domain.Product
	listings      map[string]*domain.Listing
	orders        map[string]*domain.Order
	refunds       map[string]*domain.Refund
	issues        map[string]*domain.Issue
	notifications map[string]*domain.ChannelNotification
	subscriptions map[string]*domain.Subscription
	revocations   map[string]*domain.StoreRevocation
	awards        map[string]*domain.Award
	trial         *domain.Trial
	terms         map[string]*domain.Term
	segments      []*domain.Segment
	states        map[string]*domain.MembershipState
	changes       []*domain.MembershipChange
	// LockedUsers 记下 LockUser 的调用（按顺序），测试据此检查先锁用户。
	LockedUsers []string
	// SegmentWrites、StateWrites 数时段和快照的写入次数，测试据此检查重排没有变化时不写库。
	SegmentWrites, StateWrites int
	redeemBatches              map[string]*domain.RedeemBatch
	redeemCodes                map[string]*domain.RedeemCode
	redeemClaims               map[string]bool
	promotions                 map[string]*domain.Promotion
	redemptions                map[string]*domain.Redemption
	// Now 是 fake 写 created_at 用的时钟，为 nil 时用 time.Now；测试让它和 Service 的时钟一致。
	Now func() time.Time
}

func NewStore() *Store {
	return &Store{
		products: map[string]*domain.Product{}, listings: map[string]*domain.Listing{}, orders: map[string]*domain.Order{},
		states: map[string]*domain.MembershipState{}, terms: map[string]*domain.Term{},
		notifications: map[string]*domain.ChannelNotification{}, subscriptions: map[string]*domain.Subscription{}, revocations: map[string]*domain.StoreRevocation{},
		refunds: map[string]*domain.Refund{}, issues: map[string]*domain.Issue{},
		awards:        map[string]*domain.Award{},
		redeemBatches: map[string]*domain.RedeemBatch{}, redeemCodes: map[string]*domain.RedeemCode{}, redeemClaims: map[string]bool{},
		promotions: map[string]*domain.Promotion{}, redemptions: map[string]*domain.Redemption{},
	}
}

func (f *Store) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

func clone[T any](v *T) *T { return new(*v) }

// Deps 是全部 Repository 都接到这个 Store、工作单元立即执行的 domain.Deps；用户目录是空的 Users，时钟用 f.Now。
// 发布方、渠道和配置由调用方补上。
func (f *Store) Deps() domain.Deps {
	return domain.Deps{
		Catalog: f, Orders: f, Refunds: f, Issues: f, Awards: f, Trials: f, Redeem: f, Promotions: f,
		Notifications: f, Subscriptions: f, Memberships: f, UserData: f,
		Users: Users{}, UoW: immediate{}, Now: f.Now,
	}
}

// ---- CatalogRepository ----

func (f *Store) CreateProduct(_ context.Context, v *domain.Product) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.products {
		if p.Code == v.Code {
			return domain.ErrProductCodeTaken
		}
	}
	now := f.now()
	v.CreatedAt, v.UpdatedAt = now, now
	f.products[v.ID] = cloneProduct(v)
	return nil
}

func cloneProduct(v *domain.Product) *domain.Product {
	c := clone(v)
	return c
}

// cloneConditions 深拷贝条件：存进假仓库的值不能和调用方共用切片和指针。
func cloneConditions(v domain.Conditions) domain.Conditions {
	c := v
	c.Platforms, c.OS, c.Rules = slices.Clone(v.Platforms), slices.Clone(v.OS), slices.Clone(v.Rules)
	return c
}

func (f *Store) UpdateProduct(_ context.Context, v *domain.Product) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, ok := f.products[v.ID]
	if !ok {
		return domain.ErrProductNotFound
	}
	if cur.Version != v.Version {
		return domain.ErrProductConflict
	}
	for _, p := range f.products {
		if p.ID != v.ID && p.Code == v.Code {
			return domain.ErrProductCodeTaken
		}
	}
	v.Version++
	v.CreatedAt, v.UpdatedAt = cur.CreatedAt, f.now()
	f.products[v.ID] = cloneProduct(v)
	return nil
}

func (f *Store) GetProduct(_ context.Context, id string) (*domain.Product, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.products[id]
	if !ok {
		return nil, domain.ErrProductNotFound
	}
	return cloneProduct(v), nil
}

func (f *Store) ProductByCode(_ context.Context, code string) (*domain.Product, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.products {
		if p.Code == code {
			return cloneProduct(p), nil
		}
	}
	return nil, domain.ErrProductNotFound
}

func (f *Store) ProductsByIDs(_ context.Context, ids []string) ([]*domain.Product, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.Product{}
	for _, id := range ids {
		if v, ok := f.products[id]; ok {
			out = append(out, cloneProduct(v))
		}
	}
	return out, nil
}

func (f *Store) ProductsByStatus(_ context.Context, statuses []domain.ProductStatus) ([]*domain.Product, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.Product
	for _, v := range f.products {
		if slices.Contains(statuses, v.Status) {
			out = append(out, cloneProduct(v))
		}
	}
	slices.SortFunc(out, func(a, b *domain.Product) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (f *Store) ListProducts(_ context.Context, flt domain.ProductFilter, s page.Sort, p page.Request) (page.Result[*domain.Product], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var all []*domain.Product
	for _, v := range f.products {
		if flt.Keyword != "" && !strings.Contains(strings.ToLower(v.Title), strings.ToLower(flt.Keyword)) &&
			!strings.Contains(v.Code, strings.ToLower(flt.Keyword)) {
			continue
		}
		if len(flt.Kind) > 0 && !slices.Contains(flt.Kind, v.Kind) || len(flt.Status) > 0 && !slices.Contains(flt.Status, v.Status) {
			continue
		}
		all = append(all, cloneProduct(v))
	}
	slices.SortFunc(all, func(a, b *domain.Product) int {
		c := 0
		switch s.Field {
		case "code":
			c = strings.Compare(a.Code, b.Code)
		default:
			c = a.CreatedAt.Compare(b.CreatedAt)
		}
		if c == 0 {
			c = strings.Compare(a.ID, b.ID)
		}
		if s.Desc {
			c = -c
		}
		return c
	})
	total := len(all)
	start := min(p.Offset(), total)
	end := min(start+p.Size(), total)
	return page.Result[*domain.Product]{Items: all[start:end], Total: min(total, page.MaxTotal), TotalCapped: total > page.MaxTotal}, nil
}

func cloneListing(v *domain.Listing) *domain.Listing {
	c := clone(v)
	c.ExternalRef = maps.Clone(v.ExternalRef)
	c.Audience = cloneConditions(v.Audience)
	return c
}

func (f *Store) listingTaken(v *domain.Listing) bool {
	key := v.ExternalKey()
	if key == "" {
		return false
	}
	for _, l := range f.listings {
		if l.ID != v.ID && l.Channel == v.Channel && l.ChannelApp == v.ChannelApp && l.ExternalKey() == key {
			return true
		}
	}
	return false
}

func (f *Store) CreateListing(_ context.Context, v *domain.Listing) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listingTaken(v) {
		return domain.ErrListingTaken
	}
	now := f.now()
	v.CreatedAt, v.UpdatedAt = now, now
	f.listings[v.ID] = cloneListing(v)
	return nil
}

func (f *Store) UpdateListing(_ context.Context, v *domain.Listing) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, ok := f.listings[v.ID]
	if !ok {
		return domain.ErrListingNotFound
	}
	if cur.Version != v.Version {
		return domain.ErrListingConflict
	}
	if f.listingTaken(v) {
		return domain.ErrListingTaken
	}
	v.Version++
	v.CreatedAt, v.UpdatedAt = cur.CreatedAt, f.now()
	f.listings[v.ID] = cloneListing(v)
	return nil
}

func (f *Store) GetListing(_ context.Context, id string) (*domain.Listing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.listings[id]
	if !ok {
		return nil, domain.ErrListingNotFound
	}
	return cloneListing(v), nil
}

func (f *Store) sortedListings(keep func(*domain.Listing) bool) []*domain.Listing {
	out := []*domain.Listing{}
	for _, v := range f.listings {
		if keep(v) {
			out = append(out, cloneListing(v))
		}
	}
	slices.SortFunc(out, func(a, b *domain.Listing) int {
		return cmp.Or(cmp.Compare(a.Sort, b.Sort), a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	return out
}

func (f *Store) ListingsByProduct(_ context.Context, productID string) ([]*domain.Listing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sortedListings(func(l *domain.Listing) bool { return l.ProductID == productID }), nil
}

func (f *Store) ListingsByProducts(_ context.Context, productIDs []string) ([]*domain.Listing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sortedListings(func(l *domain.Listing) bool { return slices.Contains(productIDs, l.ProductID) }), nil
}

func (f *Store) ActiveListings(context.Context) ([]*domain.Listing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sortedListings(func(l *domain.Listing) bool { return l.Status == domain.ListingActive }), nil
}

// ---- OrderRepository ----

func cloneOrder(v *domain.Order) *domain.Order {
	c := clone(v)
	c.ClientPayload = maps.Clone(v.ClientPayload)
	if v.ClientPayloadExpiresAt != nil {
		c.ClientPayloadExpiresAt = clone(v.ClientPayloadExpiresAt)
	}
	if v.DeliveryConfirmedAt != nil {
		c.DeliveryConfirmedAt = clone(v.DeliveryConfirmedAt)
	}
	if v.NextCheckAt != nil {
		c.NextCheckAt = clone(v.NextCheckAt)
	}
	return c
}

func (f *Store) Create(_ context.Context, v *domain.Order) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, o := range f.orders {
		if o.UserID == v.UserID && o.IdempotencyKey == v.IdempotencyKey {
			return domain.ErrIdempotencyKeyTaken
		}
	}
	now := f.now()
	v.CreatedAt, v.UpdatedAt = now, now
	f.orders[v.ID] = cloneOrder(v)
	return nil
}

func (f *Store) Get(_ context.Context, id string) (*domain.Order, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.orders[id]
	if !ok {
		return nil, domain.ErrOrderNotFound
	}
	return cloneOrder(v), nil
}

func (f *Store) Lock(ctx context.Context, id string) (*domain.Order, error) { return f.Get(ctx, id) }

func (f *Store) GetByIdempotencyKey(_ context.Context, userID, key string) (*domain.Order, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, o := range f.orders {
		if o.UserID == userID && o.IdempotencyKey == key {
			return cloneOrder(o), nil
		}
	}
	return nil, domain.ErrOrderNotFound
}

func (f *Store) SetInvocation(_ context.Context, id string, inv domain.Invocation, usableAfter time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orders[id]
	if !ok {
		return false, domain.ErrOrderNotFound
	}
	if o.Status != domain.OrderPending || !o.ExpiresAt.After(usableAfter) || !inv.ExpiresAt.After(usableAfter) {
		return false, nil
	}
	o.ClientPayload, o.ClientPayloadExpiresAt, o.UpdatedAt = maps.Clone(inv.Payload), &inv.ExpiresAt, f.now()
	o.Payer, o.Sandbox = inv.Payer, inv.Sandbox
	return true, nil
}

func (f *Store) MarkDeliveryConfirmed(_ context.Context, id string, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if o, ok := f.orders[id]; ok && o.Fulfillment == domain.FulfillmentDelivered && o.DeliveryConfirmedAt == nil {
		o.DeliveryConfirmedAt = &at
	}
	return nil
}

func (f *Store) UnconfirmedDeliveries(_ context.Context, channels []string, paidBefore, now time.Time, limit int) ([]*domain.Order, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var due []*domain.Order
	for _, o := range f.orders {
		if slices.Contains(channels, o.Channel) && o.Fulfillment == domain.FulfillmentDelivered && o.DeliveryConfirmedAt == nil &&
			o.PaidAt != nil && !o.PaidAt.After(paidBefore) && (o.NextCheckAt == nil || !o.NextCheckAt.After(now)) {
			due = append(due, o)
		}
	}
	slices.SortFunc(due, func(a, b *domain.Order) int { return cmp.Or(a.PaidAt.Compare(*b.PaidAt), cmp.Compare(a.ID, b.ID)) })
	out := make([]*domain.Order, 0, len(due))
	for _, o := range due[:min(limit, len(due))] {
		out = append(out, cloneOrder(o))
	}
	return out, nil
}

func (f *Store) ScheduleCheck(_ context.Context, id string, next time.Time) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orders[id]
	if !ok {
		return 0, domain.ErrOrderNotFound
	}
	o.CheckAttempts++
	o.NextCheckAt = &next
	return o.CheckAttempts, nil
}

func (f *Store) MarkPaid(_ context.Context, id, txnID string, paidAt time.Time, ff domain.Fulfillment) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orders[id]
	if !ok {
		return domain.ErrOrderNotFound
	}
	if o.Status == domain.OrderPaid {
		return nil
	}
	for _, x := range f.orders {
		if x.ID != id && x.Channel == o.Channel && x.ChannelTxnID == txnID {
			return domain.ErrChannelTxnTaken
		}
	}
	o.Status, o.ChannelTxnID, o.PaidAt, o.Fulfillment, o.UpdatedAt = domain.OrderPaid, txnID, &paidAt, ff, f.now()
	o.CheckAttempts, o.NextCheckAt = 0, nil
	return nil
}

func (f *Store) MarkClosed(_ context.Context, id string, closedAt time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orders[id]
	if !ok || o.Status != domain.OrderPending {
		return false, nil
	}
	o.Status, o.ClosedAt, o.UpdatedAt = domain.OrderClosed, &closedAt, f.now()
	return true, nil
}

func (f *Store) DueOrders(_ context.Context, now time.Time, limit int) ([]*domain.Order, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.Order
	for _, o := range f.orders {
		if o.Status == domain.OrderPending && !o.ExpiresAt.After(now) && (o.NextCheckAt == nil || !o.NextCheckAt.After(now)) {
			out = append(out, cloneOrder(o))
		}
	}
	slices.SortFunc(out, func(a, b *domain.Order) int {
		return cmp.Or(a.ExpiresAt.Compare(b.ExpiresAt), cmp.Compare(a.ID, b.ID))
	})
	return out[:min(limit, len(out))], nil
}

func (f *Store) AddRefunded(_ context.Context, id string, cents int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orders[id]
	if !ok {
		return domain.ErrOrderNotFound
	}
	if o.RefundedCents+cents > o.AmountCents {
		return fmt.Errorf("fake: refunded %d + %d exceeds amount %d", o.RefundedCents, cents, o.AmountCents)
	}
	o.RefundedCents += cents
	return nil
}

// ---- RefundRepository ----

func cloneRefund(v *domain.Refund) *domain.Refund {
	c := clone(v)
	if v.SucceededAt != nil {
		c.SucceededAt = clone(v.SucceededAt)
	}
	return c
}

func (f *Store) CreateRefund(_ context.Context, v *domain.Refund) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.refunds {
		if r.OrderID == v.OrderID && r.IdempotencyKey == v.IdempotencyKey ||
			v.ChannelRefundID != "" && r.Channel == v.Channel && r.ChannelRefundID == v.ChannelRefundID {
			return domain.ErrRefundKeyTaken
		}
	}
	now := f.now()
	v.CreatedAt, v.UpdatedAt = now, now
	f.refunds[v.ID] = cloneRefund(v)
	return nil
}

func (f *Store) GetRefund(_ context.Context, id string) (*domain.Refund, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.refunds[id]
	if !ok {
		return nil, domain.ErrRefundNotFound
	}
	return cloneRefund(r), nil
}

func (f *Store) LockRefund(ctx context.Context, id string) (*domain.Refund, error) {
	return f.GetRefund(ctx, id)
}

func (f *Store) RefundByChannelRefundID(_ context.Context, channel, channelRefundID string) (*domain.Refund, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.refunds {
		if r.Channel == channel && r.ChannelRefundID == channelRefundID {
			return cloneRefund(r), nil
		}
	}
	return nil, domain.ErrRefundNotFound
}

func (f *Store) RefundByKey(_ context.Context, orderID, key string) (*domain.Refund, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.refunds {
		if r.OrderID == orderID && r.IdempotencyKey == key {
			return cloneRefund(r), nil
		}
	}
	return nil, domain.ErrRefundNotFound
}

func (f *Store) RefundsByOrder(_ context.Context, orderID string) ([]*domain.Refund, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.Refund{}
	for _, id := range slices.Sorted(maps.Keys(f.refunds)) {
		if r := f.refunds[id]; r.OrderID == orderID {
			out = append(out, cloneRefund(r))
		}
	}
	return out, nil
}

func (f *Store) SaveRefund(_ context.Context, v *domain.Refund) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, ok := f.refunds[v.ID]
	if !ok {
		return domain.ErrRefundNotFound
	}
	cur.Status, cur.ChannelRefundID, cur.Failure, cur.UpdatedAt = v.Status, v.ChannelRefundID, v.Failure, f.now()
	cur.AmountKnown, cur.RevokesAccess, cur.ObservedAt, cur.ReversedAt = v.AmountKnown, v.RevokesAccess, v.ObservedAt, v.ReversedAt
	cur.SucceededAt = nil
	if v.SucceededAt != nil {
		cur.SucceededAt = clone(v.SucceededAt)
	}
	v.UpdatedAt = cur.UpdatedAt
	return nil
}

func (f *Store) DueRefunds(_ context.Context, before time.Time, limit int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var due []*domain.Refund
	for _, r := range f.refunds {
		if (r.Status == domain.RefundPending || r.Status == domain.RefundAbnormal) && !r.UpdatedAt.After(before) {
			due = append(due, r)
		}
	}
	slices.SortFunc(due, func(a, b *domain.Refund) int {
		return cmp.Or(a.UpdatedAt.Compare(b.UpdatedAt), cmp.Compare(a.ID, b.ID))
	})
	out := []string{}
	for _, r := range due[:min(limit, len(due))] {
		out = append(out, r.ID)
	}
	return out, nil
}

// Refunds 是全部退款，按 ID 排序。
func (f *Store) Refunds() []*domain.Refund {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.Refund{}
	for _, id := range slices.Sorted(maps.Keys(f.refunds)) {
		out = append(out, cloneRefund(f.refunds[id]))
	}
	return out
}

// ---- IssueRepository ----

func (f *Store) RecordIssue(_ context.Context, v *domain.Issue) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.issues {
		if x.DedupeKey == v.DedupeKey {
			if x.Status != domain.IssueResolved {
				return false, nil
			}
			x.Detail += "\n" + v.Detail
			x.Status, x.ResolvedBy, x.Resolution, x.ResolvedAt = domain.IssueOpen, "", "", nil
			return true, nil
		}
	}
	v.CreatedAt = f.now()
	f.issues[v.ID] = clone(v)
	return true, nil
}

func (f *Store) ResolveIssue(_ context.Context, id, staffID, resolution string, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	x, ok := f.issues[id]
	if !ok {
		return domain.ErrIssueNotFound
	}
	if x.Status == domain.IssueResolved {
		return nil
	}
	x.Status, x.ResolvedBy, x.Resolution, x.ResolvedAt = domain.IssueResolved, staffID, resolution, &at
	return nil
}

// Issues 是全部待处理记录，按 ID 排序。
func (f *Store) Issues() []*domain.Issue {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.Issue{}
	for _, id := range slices.Sorted(maps.Keys(f.issues)) {
		out = append(out, clone(f.issues[id]))
	}
	return out
}

// encodeCursor、decodeCursor 是 fake 自己的 cursor 格式：调用方只把 cursor 当不透明字符串传递。
func encodeCursor(t time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, "%d|%s", t.UnixNano(), id))
}

func decodeCursor(c string) (time.Time, string, bool, error) {
	if c == "" {
		return time.Time{}, "", false, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return time.Time{}, "", false, err
	}
	ns, id, ok := strings.Cut(string(raw), "|")
	n, err := strconv.ParseInt(ns, 10, 64)
	if !ok || err != nil || id == "" {
		return time.Time{}, "", false, fmt.Errorf("bad cursor")
	}
	return time.Unix(0, n), id, true, nil
}

// pageDesc 按 (created_at, id) 倒序做 cursor 分页。
func pageDesc[T any](all []T, key func(T) (time.Time, string), cursor string, limit int) ([]T, string, error) {
	if limit <= 0 || limit > domain.MaxListLimit {
		limit = domain.DefaultListLimit
	}
	at, id, ok, err := decodeCursor(cursor)
	if err != nil {
		return nil, "", domain.ErrInvalidCursor
	}
	slices.SortFunc(all, func(a, b T) int {
		ta, ia := key(a)
		tb, ib := key(b)
		return cmp.Or(tb.Compare(ta), strings.Compare(ib, ia))
	})
	out := []T{}
	for _, v := range all {
		t, i := key(v)
		if ok && (t.After(at) || t.Equal(at) && i >= id) {
			continue
		}
		out = append(out, v)
		if len(out) > limit {
			break
		}
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		t, i := key(out[limit-1])
		next = encodeCursor(t, i)
	}
	return out, next, nil
}

func (f *Store) HasPaid(_ context.Context, userID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, o := range f.orders {
		if o.UserID == userID && o.Status == domain.OrderPaid {
			return true, nil
		}
	}
	return false, nil
}

func (f *Store) PageByUser(_ context.Context, userID, cursor string, limit int) ([]*domain.Order, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var all []*domain.Order
	for _, o := range f.orders {
		if o.UserID == userID {
			all = append(all, cloneOrder(o))
		}
	}
	return pageDesc(all, func(o *domain.Order) (time.Time, string) { return o.CreatedAt, o.ID }, cursor, limit)
}

// ---- ChannelNotificationRepository ----

func cloneNotification(v *domain.ChannelNotification) *domain.ChannelNotification {
	c := clone(v)
	if v.Notification.Payment != nil {
		c.Notification.Payment = clone(v.Notification.Payment)
	}
	if v.Notification.Refund != nil {
		c.Notification.Refund = clone(v.Notification.Refund)
	}
	if v.Notification.StoreEvent != nil {
		c.Notification.StoreEvent = clone(v.Notification.StoreEvent)
	}
	return c
}

// ChannelNotifications 是收件箱里的全部通知，按 ID 排序。
func (f *Store) ChannelNotifications() []*domain.ChannelNotification {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.ChannelNotification
	for _, id := range slices.Sorted(maps.Keys(f.notifications)) {
		out = append(out, cloneNotification(f.notifications[id]))
	}
	return out
}

func (f *Store) InsertNotification(_ context.Context, v *domain.ChannelNotification) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range f.notifications {
		if e.Channel == v.Channel && e.Notification.NotificationID == v.Notification.NotificationID {
			return false, nil
		}
	}
	f.notifications[v.ID] = cloneNotification(v)
	return true, nil
}

func (f *Store) LockNotification(_ context.Context, id string) (*domain.ChannelNotification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.notifications[id]
	if !ok {
		return nil, domain.ErrChannelNotificationNotFound
	}
	return cloneNotification(v), nil
}

func (f *Store) FinishNotification(_ context.Context, id string, status domain.NotificationStatus, reason string, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.notifications[id]
	if !ok {
		return domain.ErrChannelNotificationNotFound
	}
	v.Status, v.Error, v.ProcessedAt = status, reason, &at
	return nil
}

func (f *Store) PurgeNotifications(_ context.Context, before time.Time, limit int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, id := range slices.Sorted(maps.Keys(f.notifications)) {
		v := f.notifications[id]
		at := v.ProcessedAt
		if at == nil {
			at = &v.ReceivedAt
		}
		if n < limit && (v.Status == domain.NotificationDone || v.Status == domain.NotificationUnclaimed) && at.Before(before) {
			delete(f.notifications, id)
			n++
		}
	}
	return n, nil
}

// ---- 其它替身 ----

// Publisher 记录发布的事件和入队的任务；Err 不为空时发布会员事件失败（测试事务回滚用）。
type Publisher struct {
	Err                  error
	mu                   sync.Mutex
	Events               []events.MembershipChanged
	ChannelNotifications []string
	OrderSyncs           []string
	Refunds              []string
	AwardRevokes         []AwardRevokeTask
	SubscriptionSyncs    []string
}

type AwardRevokeTask struct {
	AwardID string
	BatchID string
	StaffID string
	Reason  string
}

func (p *Publisher) EnqueueSubscriptionSync(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.SubscriptionSyncs = append(p.SubscriptionSyncs, id)
	return nil
}

func (p *Publisher) EnqueueRefund(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Refunds = append(p.Refunds, id)
	return nil
}

func (p *Publisher) EnqueueChannelNotification(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ChannelNotifications = append(p.ChannelNotifications, id)
	return nil
}

func (p *Publisher) EnqueueAwardRevoke(_ context.Context, awardID, batchID, staffID, reason string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.AwardRevokes = append(p.AwardRevokes, AwardRevokeTask{AwardID: awardID, BatchID: batchID, StaffID: staffID, Reason: reason})
	return p.Err
}

func (p *Publisher) EnqueueOrderSync(_ context.Context, orderID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.OrderSyncs = append(p.OrderSyncs, orderID)
	return nil
}

func (p *Publisher) PublishMembershipChanged(_ context.Context, e events.MembershipChanged) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Err != nil {
		return p.Err
	}
	p.Events = append(p.Events, e)
	return nil
}

// Users 是 UserDirectory 的替身：Live 显式覆盖 DefaultLive；没覆盖时默认不存活。
type Users struct {
	Live        map[string]bool
	DefaultLive bool
}

func (u Users) LiveUsers(_ context.Context, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, id := range ids {
		live, ok := u.Live[id]
		if !ok {
			live = u.DefaultLive
		}
		if live {
			out[id] = true
		}
	}
	return out, nil
}

// Checkout 是我方发起支付的渠道替身，实现场景解析、预下单、查单、关单和通知：
//   - 场景是支付环境的名字（如 desktop_web），应用是 "app-"+场景；环境为空和 Unavailable 里的场景返回
//     ErrPaymentSceneUnavailable；
//   - 预下单记录请求，Err 不为空时失败；调起参数的有效期是 InvocationTTL（为 0 时 2 小时）；
//   - Pay 模拟用户在渠道付款，之后查单返回已支付；预下单过的订单查单是待支付（HideUnpaid 时是不存在），关过的是已关闭，
//     其它是不存在；
//   - Notify 构造一条验签能通过的通知。
type Checkout struct {
	ChannelName string
	Err         error
	// Unavailable 是不可用的场景（模拟渠道不支持某个环境，或运维从配置里删掉了某个场景）。
	Unavailable []string
	// InvocationTTL 是调起参数从预下单起的有效期。
	InvocationTTL time.Duration
	// QueryErr 不为空时查单失败。
	QueryErr error
	// PayDuringClose 不为空时，关单那一刻用户付了这笔款（查单和关单之间的竞态）：关单失败，之后查单是已支付。
	PayDuringClose *domain.PaymentResult
	// CloseErr 不为空时关单失败（渠道暂时不可用），订单在渠道里仍是待支付。
	CloseErr error
	// HideUnpaid 模拟支付宝：用户付款前渠道里还没有交易，查单是"没有这笔订单"，但订单仍能在过期前付款。
	HideUnpaid bool
	// Queries 是收到的查单次数（含失败的）。
	Queries int
	// Now 是预下单时算有效期用的时钟，为 nil 时用 time.Now。
	Now      func() time.Time
	mu       sync.Mutex
	Requests []domain.PaymentRequest
	paid     map[string]domain.PaymentResult
	created  map[string]bool
	Closed   []string
	// RefundState 是发起退款时渠道给出的状态，为空时直接成功。RefundErr 不为空时发起退款的结果未知（返回错误）。
	RefundState domain.ChannelRefundState
	RefundErr   error
	// RefundRequests 是收到的全部发起退款请求（含按同一单号的重试）。
	RefundRequests []domain.RefundRequest
	refunds        map[string]domain.ChannelRefund
}

func (c *Checkout) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// CreateRefund 按退款单号去重：同一个单号再发起返回已有的结果，只退一次。
func (c *Checkout) CreateRefund(_ context.Context, req domain.RefundRequest) (domain.ChannelRefund, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.RefundRequests = append(c.RefundRequests, req)
	if c.RefundErr != nil {
		return domain.ChannelRefund{}, c.RefundErr
	}
	if r, ok := c.refunds[req.RefundNumber]; ok {
		return r, nil
	}
	r := domain.ChannelRefund{State: cmp.Or(c.RefundState, domain.ChannelRefundSucceeded), ChannelRefundID: "rf-" + req.RefundNumber, AmountCents: req.AmountCents}
	if r.State == domain.ChannelRefundSucceeded {
		at := c.now()
		r.SucceededAt = &at
	}
	if r.State == domain.ChannelRefundFailed || r.State == domain.ChannelRefundBlocked {
		// 被拒绝、暂时退不了的申请没有被受理，渠道里没有这个单号，之后可以用同一个单号重新申请。
		r.ChannelRefundID, r.Reason = "", "refused by fake channel"
		return r, nil
	}
	if c.refunds == nil {
		c.refunds = map[string]domain.ChannelRefund{}
	}
	c.refunds[req.RefundNumber] = r
	return r, nil
}

func (c *Checkout) QueryRefund(_ context.Context, q domain.RefundQuery) (domain.ChannelRefund, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r, ok := c.refunds[q.RefundNumber]; ok {
		return r, nil
	}
	return domain.ChannelRefund{State: domain.ChannelRefundNotFound}, nil
}

// SetRefund 改写渠道里一笔退款的状态（模拟渠道之后的处理结果，如退款中变为成功）。
func (c *Checkout) SetRefund(refundNumber string, r domain.ChannelRefund) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refunds == nil {
		c.refunds = map[string]domain.ChannelRefund{}
	}
	c.refunds[refundNumber] = r
}

func (c *Checkout) Name() string  { return c.ChannelName }
func (c *Checkout) Title() string { return c.ChannelName }

// ResolveScene 用支付环境的名字作场景（如 desktop_web），应用是 "app-" + 场景；不认识的端（环境为空）和 Unavailable 里的
// 场景不可用。
func (c *Checkout) ResolveScene(env domain.PaymentEnv) (string, string, error) {
	scene := string(env)
	if scene == "" || slices.Contains(c.Unavailable, scene) {
		return "", "", domain.ErrPaymentSceneUnavailable
	}
	return scene, "app-" + scene, nil
}

// Currencies 是替身能收的币种：人民币和美元。

func (c *Checkout) CreatePayment(_ context.Context, req domain.PaymentRequest) (*domain.Invocation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Requests = append(c.Requests, req)
	if c.Err != nil {
		return nil, c.Err
	}
	now, ttl := time.Now(), c.InvocationTTL
	if c.Now != nil {
		now = c.Now()
	}
	if ttl == 0 {
		ttl = 2 * time.Hour
	}
	if c.created == nil {
		c.created = map[string]bool{}
	}
	c.created[req.OrderNumber] = true
	return &domain.Invocation{
		Payload:   map[string]any{"prepay_id": fmt.Sprintf("prepay-%s-%d", req.OrderNumber, len(c.Requests)), "scene": req.Scene},
		ExpiresAt: now.Add(ttl),
	}, nil
}

// Pay 记下渠道里这笔订单已支付。
func (c *Checkout) Pay(orderNumber string, r domain.PaymentResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.paid == nil {
		c.paid = map[string]domain.PaymentResult{}
	}
	c.paid[orderNumber] = r
}

func (c *Checkout) QueryPayment(_ context.Context, q domain.PaymentQuery) (domain.PaymentStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Queries++
	if c.QueryErr != nil {
		return domain.PaymentStatus{}, c.QueryErr
	}
	if r, ok := c.paid[q.OrderNumber]; ok {
		return domain.PaymentStatus{State: domain.PaymentPaid, Result: &r}, nil
	}
	if slices.Contains(c.Closed, q.OrderNumber) {
		return domain.PaymentStatus{State: domain.PaymentClosed}, nil
	}
	if c.created[q.OrderNumber] && !c.HideUnpaid {
		return domain.PaymentStatus{State: domain.PaymentPending}, nil
	}
	return domain.PaymentStatus{State: domain.PaymentNotFound}, nil
}

func (c *Checkout) ClosePayment(_ context.Context, q domain.PaymentQuery) error {
	if c.PayDuringClose != nil {
		c.Pay(q.OrderNumber, *c.PayDuringClose)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.paid[q.OrderNumber]; ok {
		return errors.New("fake channel: order already paid")
	}
	if c.CloseErr != nil {
		return c.CloseErr
	}
	c.Closed = append(c.Closed, q.OrderNumber)
	return nil
}

// signatureHeader 是替身的"签名"：值为 valid 时验签通过。
const signatureHeader = "X-Fake-Signature"

// Notify 把一条通知编码成渠道发来的原始请求，signed 为 false 时验签失败。
func (c *Checkout) Notify(n domain.Notification, signed bool) domain.RawNotification {
	body, err := json.Marshal(n)
	if err != nil {
		panic(err)
	}
	h := http.Header{}
	if signed {
		h.Set(signatureHeader, "valid")
	}
	return domain.RawNotification{Header: h, Body: body}
}

func (c *Checkout) ParseNotification(_ context.Context, raw domain.RawNotification) (*domain.Notification, error) {
	if raw.Header.Get(signatureHeader) != "valid" {
		return nil, domain.ErrNotificationInvalid
	}
	var n domain.Notification
	if err := json.Unmarshal(raw.Body, &n); err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrNotificationInvalid, err)
	}
	return &n, nil
}

func (c *Checkout) Reply(_ domain.RawNotification, _ *domain.Notification, ok bool) domain.NotificationAck {
	if ok {
		return domain.NotificationAck{Status: http.StatusNoContent}
	}
	return domain.NotificationAck{Status: http.StatusInternalServerError, ContentType: "application/json", Body: []byte(`{"code":"FAIL"}`)}
}
