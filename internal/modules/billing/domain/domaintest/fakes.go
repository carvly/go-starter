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
	meters        map[string]*domain.Meter
	rates         []*domain.Rate
	orders        map[string]*domain.Order
	upgrades      []domain.OrderUpgrade
	refunds       map[string]*domain.Refund
	issues        map[string]*domain.Issue
	segments      []*domain.Segment
	states        map[string]*domain.EntitlementState
	allowances    map[string]*domain.Allowance
	buckets       map[string]*domain.Bucket
	usages        map[string]*domain.Usage
	allocations   []domain.Allocation
	debts         map[string]*domain.Debt
	notifications map[string]*domain.ChannelNotification
	subscriptions map[string]*domain.Subscription
	revocations   map[string]*domain.StoreRevocation
	awards        map[string]*domain.Award
	redeemBatches map[string]*domain.RedeemBatch
	redeemCodes   map[string]*domain.RedeemCode
	redeemClaims  map[string]bool
	promotions    map[string]*domain.Promotion
	redemptions   map[string]*domain.Redemption
	reclaims      []*domain.ReclaimLog
	// Now 是 fake 写 created_at 用的时钟，为 nil 时用 time.Now；测试让它和 Service 的时钟一致。
	Now func() time.Time
}

func NewStore() *Store {
	return &Store{
		products: map[string]*domain.Product{}, listings: map[string]*domain.Listing{},
		meters: map[string]*domain.Meter{}, orders: map[string]*domain.Order{},
		states: map[string]*domain.EntitlementState{}, allowances: map[string]*domain.Allowance{},
		buckets: map[string]*domain.Bucket{}, usages: map[string]*domain.Usage{}, debts: map[string]*domain.Debt{},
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
		Catalog: f, Meters: f, Orders: f, Refunds: f, Issues: f, Awards: f, Redeem: f, Promotions: f,
		Notifications: f, Subscriptions: f, Reclaims: f, Entitlements: f, Quota: f, UserData: f,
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
	c.Grants = slices.Clone(v.Grants)
	if v.PurchaseRequires != nil {
		c.PurchaseRequires = clone(v.PurchaseRequires)
	}
	if v.Trial != nil {
		c.Trial = clone(v.Trial)
		c.Trial.Rules = slices.Clone(v.Trial.Rules)
	}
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
	c.Prices = slices.Clone(v.Prices)
	c.Audience.Platforms = slices.Clone(v.Audience.Platforms)
	c.Audience.OS = slices.Clone(v.Audience.OS)
	c.Audience.Regions = slices.Clone(v.Audience.Regions)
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

func (f *Store) GrantKeys(context.Context) (domain.GrantKeys, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keys domain.GrantKeys
	for _, p := range f.products {
		for _, g := range p.Grants {
			switch g.Type {
			case domain.GrantQuota:
				keys.QuotaKeys = append(keys.QuotaKeys, g.Key)
			case domain.GrantTier:
				keys.TierGroups = append(keys.TierGroups, g.Group)
			}
		}
	}
	slices.Sort(keys.QuotaKeys)
	slices.Sort(keys.TierGroups)
	keys.QuotaKeys, keys.TierGroups = slices.Compact(keys.QuotaKeys), slices.Compact(keys.TierGroups)
	return keys, nil
}

// ---- MeterRepository ----

func (f *Store) CreateMeter(_ context.Context, v *domain.Meter) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.meters[v.Code]; ok {
		return domain.ErrMeterCodeTaken
	}
	now := f.now()
	v.Version = 1
	v.CreatedAt, v.UpdatedAt = now, now
	f.meters[v.Code] = clone(v)
	return nil
}

func (f *Store) UpdateMeter(_ context.Context, v *domain.Meter) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, ok := f.meters[v.Code]
	if !ok {
		return domain.ErrMeterNotFound
	}
	if cur.Version != v.Version {
		return domain.ErrMeterConflict
	}
	cur.Name, cur.Unit, cur.UpdatedAt = v.Name, v.Unit, f.now()
	cur.Version++
	*v = *clone(cur)
	return nil
}

func (f *Store) GetMeter(_ context.Context, code string) (*domain.Meter, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.meters[code]
	if !ok {
		return nil, domain.ErrMeterNotFound
	}
	return clone(v), nil
}

func (f *Store) ListMeters(context.Context) ([]*domain.Meter, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.Meter{}
	for _, code := range slices.Sorted(maps.Keys(f.meters)) {
		out = append(out, clone(f.meters[code]))
	}
	return out, nil
}

func cloneRate(v *domain.Rate) *domain.Rate {
	c := clone(v)
	if v.TierLevel != nil {
		c.TierLevel = new(*v.TierLevel)
	}
	return c
}

func (f *Store) CreateRate(_ context.Context, v *domain.Rate) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	v.CreatedAt = f.now()
	f.rates = append(f.rates, cloneRate(v))
	return nil
}

func (f *Store) Rates(_ context.Context, meterCode string) ([]*domain.Rate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.Rate{}
	for _, r := range f.rates {
		if r.MeterCode == meterCode {
			out = append(out, cloneRate(r))
		}
	}
	slices.SortFunc(out, func(a, b *domain.Rate) int {
		return cmp.Or(b.EffectiveFrom.Compare(a.EffectiveFrom), strings.Compare(b.ID, a.ID))
	})
	return out, nil
}

// ---- OrderRepository ----

func cloneOrder(v *domain.Order) *domain.Order {
	c := clone(v)
	c.ClientPayload = maps.Clone(v.ClientPayload)
	if v.ClientPayloadExpiresAt != nil {
		c.ClientPayloadExpiresAt = clone(v.ClientPayloadExpiresAt)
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

func (f *Store) SetClientPayload(_ context.Context, id string, payload map[string]any, expiresAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orders[id]
	if !ok {
		return domain.ErrOrderNotFound
	}
	if o.Status == domain.OrderPending {
		o.ClientPayload, o.ClientPayloadExpiresAt, o.UpdatedAt = maps.Clone(payload), &expiresAt, f.now()
	}
	return nil
}

func (f *Store) MarkPaid(_ context.Context, id, txnID string, paidAt time.Time) error {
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
	o.Status, o.ChannelTxnID, o.PaidAt, o.UpdatedAt = domain.OrderPaid, txnID, &paidAt, f.now()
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
		if o.Status == domain.OrderPending && !o.ExpiresAt.After(now) {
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

func (f *Store) CreateUpgrades(_ context.Context, v []domain.OrderUpgrade) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range v {
		v[i].CreatedAt = f.now()
		f.upgrades = append(f.upgrades, v[i])
	}
	return nil
}

func (f *Store) upgradesWhere(keep func(domain.OrderUpgrade) bool, by func(domain.OrderUpgrade) string) []domain.OrderUpgrade {
	out := []domain.OrderUpgrade{}
	for _, u := range f.upgrades {
		if keep(u) {
			out = append(out, u)
		}
	}
	slices.SortFunc(out, func(a, b domain.OrderUpgrade) int { return strings.Compare(by(a), by(b)) })
	return out
}

func (f *Store) Upgrades(_ context.Context, orderID string) ([]domain.OrderUpgrade, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.upgradesWhere(func(u domain.OrderUpgrade) bool { return u.OrderID == orderID },
		func(u domain.OrderUpgrade) string { return u.CardID }), nil
}

func (f *Store) Dependents(_ context.Context, upgradedID, cardID string) ([]domain.OrderUpgrade, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.upgradesWhere(func(u domain.OrderUpgrade) bool { return u.UpgradedID == upgradedID && u.CardID == cardID },
		func(u domain.OrderUpgrade) string { return u.OrderID }), nil
}

func (f *Store) MoveUpgrades(_ context.Context, cardID string, start, end time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.upgrades {
		if f.upgrades[i].CardID == cardID {
			f.upgrades[i].WindowStart, f.upgrades[i].WindowEnd = start, end
		}
	}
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
		if r.OrderID == v.OrderID && r.IdempotencyKey == v.IdempotencyKey {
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

// ---- EntitlementRepository ----

func cloneSegment(v *domain.Segment) *domain.Segment {
	c := clone(v)
	if v.EndsAt != nil {
		c.EndsAt = new(*v.EndsAt)
	}
	return c
}

func (f *Store) InsertSegment(_ context.Context, v *domain.Segment) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	v.CreatedAt = f.now()
	f.segments = append(f.segments, cloneSegment(v))
	return nil
}

func (f *Store) Segments(_ context.Context, userID, typ, name string) ([]*domain.Segment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.Segment{}
	for _, s := range f.segments {
		if s.UserID == userID && s.Type == typ && s.Name == name {
			out = append(out, cloneSegment(s))
		}
	}
	return out, nil
}

func (f *Store) LockUser(context.Context, string) error { return nil }

func (f *Store) SegmentsBySource(_ context.Context, sourceType domain.SourceType, sourceID string) ([]*domain.Segment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.Segment{}
	for _, s := range f.segments {
		if s.SourceType == sourceType && s.SourceID == sourceID {
			out = append(out, cloneSegment(s))
		}
	}
	return out, nil
}

func (f *Store) OwnedProducts(_ context.Context, userID string, at time.Time) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := map[string]bool{}
	for _, s := range f.segments {
		if s.UserID == userID && (s.EndsAt == nil || s.EndsAt.After(at)) {
			seen[s.ProductID] = true
		}
	}
	return slices.Sorted(maps.Keys(seen)), nil
}

func (f *Store) PendingSegments(_ context.Context, userID string, at time.Time) ([]*domain.Segment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.Segment{}
	for _, s := range f.segments {
		if s.UserID == userID && s.StartsAt.After(at) {
			out = append(out, cloneSegment(s))
		}
	}
	slices.SortFunc(out, func(a, b *domain.Segment) int {
		return cmp.Or(a.StartsAt.Compare(b.StartsAt), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (f *Store) EndSegment(_ context.Context, id string, endsAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.segments {
		if s.ID == id {
			s.EndsAt = &endsAt
		}
	}
	return nil
}

func (f *Store) DeleteSegment(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.segments = slices.DeleteFunc(f.segments, func(s *domain.Segment) bool { return s.ID == id })
	return nil
}

func stateKey(userID, typ, name string) string { return userID + "|" + typ + "|" + name }

func cloneState(v *domain.EntitlementState) *domain.EntitlementState {
	c := clone(v)
	if v.ValidUntil != nil {
		c.ValidUntil = new(*v.ValidUntil)
	}
	return c
}

func (f *Store) LockState(_ context.Context, userID, typ, name string) (*domain.EntitlementState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := stateKey(userID, typ, name)
	st, ok := f.states[k]
	if !ok {
		st = &domain.EntitlementState{UserID: userID, Type: typ, Name: name, UpdatedAt: f.now()}
		f.states[k] = st
	}
	return cloneState(st), nil
}

func (f *Store) SaveState(_ context.Context, v *domain.EntitlementState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.states[stateKey(v.UserID, v.Type, v.Name)]; !ok {
		return fmt.Errorf("fake: save entitlement state %s/%s/%s: no such state", v.UserID, v.Type, v.Name)
	}
	v.UpdatedAt = f.now()
	f.states[stateKey(v.UserID, v.Type, v.Name)] = cloneState(v)
	return nil
}

func (f *Store) States(_ context.Context, userID string) ([]*domain.EntitlementState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.EntitlementState{}
	for _, k := range slices.Sorted(maps.Keys(f.states)) {
		if st := f.states[k]; st.UserID == userID {
			out = append(out, cloneState(st))
		}
	}
	return out, nil
}

func (f *Store) DueStates(_ context.Context, now time.Time, limit int) ([]*domain.EntitlementState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.EntitlementState{}
	for _, k := range slices.Sorted(maps.Keys(f.states)) {
		st := f.states[k]
		if st.ValidUntil != nil && !st.ValidUntil.After(now) && len(out) < limit {
			out = append(out, cloneState(st))
		}
	}
	return out, nil
}

// ---- QuotaRepository ----

func (f *Store) LockAccount(context.Context, string, string) error { return nil }

func (f *Store) CreateAllowance(_ context.Context, v *domain.Allowance) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	v.CreatedAt, v.UpdatedAt = now, now
	f.allowances[v.ID] = clone(v)
	return nil
}

func (f *Store) LockAllowance(_ context.Context, id string) (*domain.Allowance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.allowances[id]
	if !ok {
		return nil, domain.ErrAllowanceNotFound
	}
	return clone(v), nil
}

func (f *Store) SaveAllowance(_ context.Context, v *domain.Allowance) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, ok := f.allowances[v.ID]
	if !ok {
		return domain.ErrAllowanceNotFound
	}
	cur.Amount, cur.Per, cur.AnchorAt, cur.Issued, cur.NextAt, cur.EndsAt, cur.Suspended, cur.UpdatedAt = v.Amount, v.Per, v.AnchorAt, v.Issued, v.NextAt, v.EndsAt, v.Suspended, f.now()
	return nil
}

func (f *Store) DueAllowances(_ context.Context, now time.Time, limit int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var due []*domain.Allowance
	for _, a := range f.allowances {
		if !a.Suspended && !a.NextAt.After(now) && a.NextAt.Before(a.EndsAt) {
			due = append(due, a)
		}
	}
	slices.SortFunc(due, func(a, b *domain.Allowance) int {
		return cmp.Or(a.NextAt.Compare(b.NextAt), strings.Compare(a.ID, b.ID))
	})
	out := []string{}
	for _, a := range due[:min(limit, len(due))] {
		out = append(out, a.ID)
	}
	return out, nil
}

func (f *Store) AllowancesBySource(_ context.Context, sourceType domain.SourceType, sourceID string) ([]*domain.Allowance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.Allowance{}
	for _, id := range slices.Sorted(maps.Keys(f.allowances)) {
		if a := f.allowances[id]; a.SourceType == sourceType && a.SourceID == sourceID {
			out = append(out, clone(a))
		}
	}
	return out, nil
}

func (f *Store) DeleteAllowance(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.allowances, id)
	return nil
}

func cloneBucket(v *domain.Bucket) *domain.Bucket {
	c := clone(v)
	for _, p := range []**time.Time{&c.PeriodStart, &c.ExpiresAt, &c.FrozenAt, &c.RevokedAt} {
		if *p != nil {
			*p = new(**p)
		}
	}
	return c
}

func (f *Store) InsertBucket(_ context.Context, v *domain.Bucket) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v.PeriodStart != nil {
		for _, b := range f.buckets {
			if b.SourceID == v.SourceID && b.PeriodStart != nil && b.PeriodStart.Equal(*v.PeriodStart) {
				return false, nil
			}
		}
	}
	v.CreatedAt = f.now()
	f.buckets[v.ID] = cloneBucket(v)
	return true, nil
}

func usableAt(b *domain.Bucket, t time.Time) bool {
	return b.Remaining > 0 && b.RevokedAt == nil && !t.Before(b.StartsAt) &&
		(b.ExpiresAt == nil || t.Before(*b.ExpiresAt)) && (b.FrozenAt == nil || t.Before(*b.FrozenAt))
}

func (f *Store) sortedBuckets(keep func(*domain.Bucket) bool) []*domain.Bucket {
	out := []*domain.Bucket{}
	for _, id := range slices.Sorted(maps.Keys(f.buckets)) {
		if b := f.buckets[id]; keep(b) {
			out = append(out, cloneBucket(b))
		}
	}
	return out
}

func (f *Store) UsableBuckets(_ context.Context, userID, key string, at time.Time) ([]*domain.Bucket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sortedBuckets(func(b *domain.Bucket) bool { return b.UserID == userID && b.Key == key && usableAt(b, at) }), nil
}

func (f *Store) SetBucketRemaining(_ context.Context, id string, remaining int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.buckets[id].Remaining = remaining
	return nil
}

func (f *Store) Buckets(_ context.Context, userID string, now time.Time) ([]*domain.Bucket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sortedBuckets(func(b *domain.Bucket) bool {
		return b.UserID == userID && b.Remaining > 0 && b.RevokedAt == nil && (b.ExpiresAt == nil || b.ExpiresAt.After(now))
	}), nil
}

func (f *Store) BucketsBySources(_ context.Context, sourceType domain.SourceType, sourceIDs []string) ([]*domain.Bucket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sortedBuckets(func(b *domain.Bucket) bool {
		return b.SourceType == sourceType && slices.Contains(sourceIDs, b.SourceID)
	}), nil
}

func (f *Store) RevokeBucket(_ context.Context, id string, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.buckets[id].RevokedAt = &at
	return nil
}

func (f *Store) InsertUsage(_ context.Context, v *domain.Usage) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.usages[v.UsageID]; ok {
		return false, nil
	}
	v.CreatedAt = f.now()
	f.usages[v.UsageID] = clone(v)
	return true, nil
}

func (f *Store) InsertAllocations(_ context.Context, v []domain.Allocation) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.allocations = append(f.allocations, v...)
	return nil
}

func (f *Store) InsertDebt(_ context.Context, v *domain.Debt) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.debts[v.UsageID]; ok {
		return fmt.Errorf("fake: insert quota debt: usage %s already has a debt", v.UsageID)
	}
	v.CreatedAt = f.now()
	f.debts[v.UsageID] = clone(v)
	return nil
}

func (f *Store) OpenDebts(_ context.Context, userID, key string) ([]*domain.Debt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*domain.Debt{}
	for _, d := range f.debts {
		if d.UserID == userID && d.Key == key && d.Remaining > 0 {
			out = append(out, clone(d))
		}
	}
	slices.SortFunc(out, func(a, b *domain.Debt) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.UsageID, b.UsageID))
	})
	return out, nil
}

func (f *Store) SetDebtRemaining(_ context.Context, usageID string, remaining int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.debts[usageID].Remaining = remaining
	return nil
}

func (f *Store) DebtTotals(_ context.Context, userID string) (map[string]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]int64{}
	for _, d := range f.debts {
		if d.UserID == userID && d.Remaining > 0 {
			out[d.Key] += d.Remaining
		}
	}
	return out, nil
}

func (f *Store) PageUsages(_ context.Context, userID, cursor string, limit int) ([]*domain.Usage, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var all []*domain.Usage
	for _, u := range f.usages {
		if u.UserID == userID {
			all = append(all, clone(u))
		}
	}
	return pageDesc(all, func(u *domain.Usage) (time.Time, string) { return u.CreatedAt, u.UsageID }, cursor, limit)
}

// BucketsOf 是用户的全部额度桶（含已到期、已用完的），按开始时间排序，测试断言用。
func (f *Store) BucketsOf(userID string) []*domain.Bucket {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.sortedBuckets(func(b *domain.Bucket) bool { return b.UserID == userID })
	slices.SortStableFunc(out, func(a, b *domain.Bucket) int { return a.StartsAt.Compare(b.StartsAt) })
	return out
}

// Allocations 是全部扣减明细，测试断言用。
func (f *Store) Allocations() []domain.Allocation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.allocations)
}

// ---- UserDataStore ----

func (f *Store) DeleteUserData(_ context.Context, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reclaims = slices.DeleteFunc(f.reclaims, func(v *domain.ReclaimLog) bool { return v.UserID == userID })
	f.segments = slices.DeleteFunc(f.segments, func(s *domain.Segment) bool { return s.UserID == userID })
	maps.DeleteFunc(f.states, func(_ string, s *domain.EntitlementState) bool { return s.UserID == userID })
	maps.DeleteFunc(f.allowances, func(_ string, a *domain.Allowance) bool { return a.UserID == userID })
	maps.DeleteFunc(f.buckets, func(_ string, b *domain.Bucket) bool { return b.UserID == userID })
	maps.DeleteFunc(f.debts, func(_ string, d *domain.Debt) bool { return d.UserID == userID })
	return nil
}

func (f *Store) UserIDsAfter(_ context.Context, after string, limit int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	set := map[string]bool{}
	for _, v := range f.reclaims {
		set[v.UserID] = true
	}
	for _, s := range f.segments {
		set[s.UserID] = true
	}
	for _, s := range f.states {
		set[s.UserID] = true
	}
	for _, a := range f.allowances {
		set[a.UserID] = true
	}
	for _, b := range f.buckets {
		set[b.UserID] = true
	}
	for _, d := range f.debts {
		set[d.UserID] = true
	}
	for _, sub := range f.subscriptions {
		set[sub.UserID] = true
	}
	out := []string{}
	for _, id := range slices.Sorted(maps.Keys(set)) {
		if id > after && len(out) < limit {
			out = append(out, id)
		}
	}
	return out, nil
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

// Publisher 记录发布的事件和入队的任务；Err 不为空时发布权益事件失败（测试事务回滚用）。
type Publisher struct {
	Err                  error
	mu                   sync.Mutex
	Events               []events.EntitlementChanged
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

func (p *Publisher) PublishEntitlementChanged(_ context.Context, e events.EntitlementChanged) error {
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
//   - 场景原样接受，空串按 "default"，应用是 "app-"+场景；"unsupported" 和 Unavailable 里的场景返回
//     ErrPaymentSceneUnavailable；
//   - 预下单记录请求，Err 不为空时失败；调起参数的有效期是 InvocationTTL（为 0 时 2 小时）；
//   - Pay 模拟用户在渠道付款，之后查单返回已支付；预下单过的订单查单是待支付，关过的是已关闭，其它是不存在；
//   - Notify 构造一条验签能通过的通知。
type Checkout struct {
	ChannelName string
	Err         error
	// Unavailable 是不再支持的场景（模拟运维从配置里删掉了某个场景）。
	Unavailable []string
	// InvocationTTL 是调起参数从预下单起的有效期。
	InvocationTTL time.Duration
	// QueryErr 不为空时查单失败。
	QueryErr error
	// PayDuringClose 不为空时，关单那一刻用户付了这笔款（查单和关单之间的竞态）：关单失败，之后查单是已支付。
	PayDuringClose *domain.PaymentResult
	// Now 是预下单时算有效期用的时钟，为 nil 时用 time.Now。
	Now      func() time.Time
	mu       sync.Mutex
	Requests []domain.PaymentRequest
	paid     map[string]domain.PaymentResult
	created  map[string]bool
	Closed   []string
	// FixedAmount 时渠道不能按任意金额收款，没有补差价升级。
	FixedAmount bool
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

// MinAmountCents：替身渠道能按任意金额收款，最少 1 分；FixedAmount 时不能（模拟金额受限的渠道，没有补差价升级）。
func (c *Checkout) MinAmountCents(string) int64 {
	if c.FixedAmount {
		return 0
	}
	return 1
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

func (c *Checkout) ResolveScene(_ domain.ClientContext, scene string) (string, string, error) {
	if scene == "" {
		scene = "default"
	}
	if scene == "unsupported" || slices.Contains(c.Unavailable, scene) {
		return "", "", domain.ErrPaymentSceneUnavailable
	}
	return scene, "app-" + scene, nil
}

// Currencies 是替身能收的币种：人民币和美元。
func (c *Checkout) Currencies() []string { return []string{"CNY", "USD"} }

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
	if c.QueryErr != nil {
		return domain.PaymentStatus{}, c.QueryErr
	}
	if r, ok := c.paid[q.OrderNumber]; ok {
		return domain.PaymentStatus{State: domain.PaymentPaid, Result: &r}, nil
	}
	if slices.Contains(c.Closed, q.OrderNumber) {
		return domain.PaymentStatus{State: domain.PaymentClosed}, nil
	}
	if c.created[q.OrderNumber] {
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

func (c *Checkout) Ack(accepted bool) domain.NotificationAck {
	if accepted {
		return domain.NotificationAck{Status: http.StatusNoContent}
	}
	return domain.NotificationAck{Status: http.StatusInternalServerError, ContentType: "application/json", Body: []byte(`{"code":"FAIL"}`)}
}
