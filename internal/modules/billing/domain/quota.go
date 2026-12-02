package domain

import (
	"cmp"
	"slices"
	"time"
)

// Bucket 是一笔发放的额度。
type Bucket struct {
	ID     string
	UserID string
	Key    string
	Kind   BucketKind
	// SourceType、SourceID：周期额度（kind=period）指向发放它的计划（allowance），其余指向产生它的来源（订单、授予）；
	// 优惠赠送（kind=bonus）指向支付成功的订单。
	SourceType SourceType
	SourceID   string
	// PeriodStart 只对周期额度有值：额度周期的起点，(SourceID, PeriodStart) 唯一，发放重复执行只发一次。
	PeriodStart *time.Time
	Granted     int64
	Remaining   int64
	StartsAt    time.Time
	// ExpiresAt 为空表示永久。
	ExpiresAt *time.Time
	// FrozenAt 在订阅暂停扣款时置位：冻结前发生的用量仍可从中扣。
	FrozenAt *time.Time
	// RevokedAt 在退款收回或员工回收时置位。
	RevokedAt    *time.Time
	RefundID     string
	RevokedBy    string
	RevokeReason string
	CreatedAt    time.Time
}

// usableAt 报告发生在 t 的用量能不能从这个桶扣：按用量发生的时刻选桶，不按处理时刻。
func (b *Bucket) usableAt(t time.Time) bool {
	return b.Remaining > 0 && b.RevokedAt == nil &&
		!t.Before(b.StartsAt) && (b.ExpiresAt == nil || t.Before(*b.ExpiresAt)) &&
		(b.FrozenAt == nil || t.Before(*b.FrozenAt))
}

// kindOrder 是同一时刻到期的桶的扣减先后：先用会清零的周期额度，再用赠送的、买的加油包、授予的，最后才动用户花钱充的余额。
var kindOrder = map[BucketKind]int{BucketPeriod: 0, BucketBonus: 1, BucketAddon: 2, BucketAward: 3, BucketTopup: 4}

// sortForDeduction 按扣减顺序排序：到期早的先扣，永久的最后；同时到期按种类；再按发放先后（充值先进先出）。
func sortForDeduction(bs []*Bucket) {
	slices.SortStableFunc(bs, func(a, b *Bucket) int {
		switch {
		case a.ExpiresAt == nil && b.ExpiresAt != nil:
			return 1
		case a.ExpiresAt != nil && b.ExpiresAt == nil:
			return -1
		case a.ExpiresAt != nil && !a.ExpiresAt.Equal(*b.ExpiresAt):
			return a.ExpiresAt.Compare(*b.ExpiresAt)
		}
		if c := cmp.Compare(kindOrder[a.Kind], kindOrder[b.Kind]); c != 0 {
			return c
		}
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}

// Allocation 是一笔用量从一个桶扣了多少。欠额被新桶抵扣时也记一条（同一笔用量、新的桶）。
type Allocation struct {
	UsageID  string
	BucketID string
	Amount   int64
}

// allocate 从已排好序的桶里依次扣 amount，改写桶的 Remaining，返回每个桶扣了多少、被扣过的桶和没扣完的部分。
func allocate(usageID string, bs []*Bucket, amount int64) (allocs []Allocation, changed []*Bucket, rest int64) {
	rest = amount
	for _, b := range bs {
		if rest == 0 {
			break
		}
		n := min(b.Remaining, rest)
		if n <= 0 {
			continue
		}
		b.Remaining -= n
		rest -= n
		allocs = append(allocs, Allocation{UsageID: usageID, BucketID: b.ID, Amount: n})
		changed = append(changed, b)
	}
	return allocs, changed, rest
}

// Usage 是一笔已扣减的用量，UsageID 由业务方生成，是幂等键。用量、扣减明细作为财务记录在用户注销后保留。
type Usage struct {
	UsageID string
	UserID  string
	Key     string
	Meter   string
	// Quantity 是业务上报的原始用量。
	Quantity int64
	// RateID 是计价使用的费率版本。
	RateID string
	// Amount 是计价后要扣的额度；Overdraft 是桶不够扣、记为欠额的部分。
	Amount     int64
	Overdraft  int64
	OccurredAt time.Time
	CreatedAt  time.Time
}

// Debt 是一笔用量没扣完的部分。该用户该 key 任何新桶入账时，先按欠额产生的先后抵扣。
type Debt struct {
	UsageID   string
	UserID    string
	Key       string
	Amount    int64
	Remaining int64
	CreatedAt time.Time
}

// Allowance 是发放计划：订阅、月卡里凡是带 per 的额度，开通时各建一条，发放只认计划、不认来源。
type Allowance struct {
	ID         string
	UserID     string
	Key        string
	Amount     int64
	Per        string
	SourceType SourceType
	SourceID   string
	// CardID 只对升级订单的差额计划有值：它依附的那张卡，一笔升级订单按每张卡各建一条。
	CardID string
	// AnchorAt 是锚点：第 n 个额度周期从 Per.AddTo(AnchorAt, n) 开始。
	AnchorAt time.Time
	// Issued 是已经发放的周期数；NextAt 是下一个周期的起点（= Per.AddTo(AnchorAt, Issued)），冗余存储供定时任务查询。
	Issued int
	NextAt time.Time
	// EndsAt 是计划结束，就是这张卡的档位时段结束；续上的卡有自己的计划，不延长它。
	EndsAt    time.Time
	Suspended bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// due 报告 now 时是否还有周期要发。
func (a *Allowance) due(now time.Time) bool {
	return !a.Suspended && !a.NextAt.After(now) && a.NextAt.Before(a.EndsAt)
}

// nextPeriod 返回下一个要发的周期桶，并把计划推进一个周期。桶在下一个锚点和计划结束中较早的时刻到期。
func (a *Allowance) nextPeriod(per Period, loc *time.Location, newID func() string) *Bucket {
	start := a.NextAt
	end := per.AddTo(a.AnchorAt, a.Issued+1, loc)
	expires := end
	if a.EndsAt.Before(end) {
		expires = a.EndsAt
	}
	a.Issued++
	a.NextAt = end
	return &Bucket{
		ID:          newID(),
		UserID:      a.UserID,
		Key:         a.Key,
		Kind:        BucketPeriod,
		SourceType:  SourceAllowance,
		SourceID:    a.ID,
		PeriodStart: &start,
		Granted:     a.Amount,
		Remaining:   a.Amount,
		StartsAt:    start,
		ExpiresAt:   &expires,
	}
}

// QuotaBalance 是一个额度 key 的余额：按桶的种类分开，另有欠额和最近一笔到期。
type QuotaBalance struct {
	Key    string
	ByKind map[BucketKind]int64
	Total  int64
	Debt   int64
	// NextExpiry 是最早到期的那批桶（同一时刻到期的合计），没有会到期的桶时为空。
	NextExpiry *Expiry
}

type Expiry struct {
	At     time.Time
	Amount int64
}

// balanceOf 汇总 now 可用的桶。
func balanceOf(key string, bs []*Bucket, debt int64, now time.Time) QuotaBalance {
	b := QuotaBalance{Key: key, ByKind: map[BucketKind]int64{}, Debt: debt}
	for _, x := range bs {
		if !x.usableAt(now) {
			continue
		}
		b.ByKind[x.Kind] += x.Remaining
		b.Total += x.Remaining
		if x.ExpiresAt == nil {
			continue
		}
		switch {
		case b.NextExpiry == nil || x.ExpiresAt.Before(b.NextExpiry.At):
			b.NextExpiry = &Expiry{At: *x.ExpiresAt, Amount: x.Remaining}
		case x.ExpiresAt.Equal(b.NextExpiry.At):
			b.NextExpiry.Amount += x.Remaining
		}
	}
	return b
}

func sortBalances(bs []QuotaBalance) {
	slices.SortFunc(bs, func(a, b QuotaBalance) int { return cmp.Compare(a.Key, b.Key) })
}
