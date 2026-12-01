package domain

import (
	"cmp"
	"context"
	"fmt"
	"math/bits"
	"slices"
	"time"

	"app.local/internal/modules/billing/events"
)

// Reclaim 是一次退款归一化后的事实。收回按商品 grants 上声明的退款策略（on_refund）处理：
//   - 档位、功能开关：revoke 在全额退款时收回，keep 保留；部分退款都保留；
//   - 额度：revoke_remaining 在全额退款时作废剩余；prorate 按这次退款占退款前未退金额的比例扣减剩余（几次部分退款累计
//     到全额时剩余正好扣完）；revoke_refunded（充值）按退款金额占实付的比例折算额度扣减剩余；keep 保留；
//   - 渠道要求立即收回（RevokesAccess）时一律收回，不看声明。
//
// 已经用掉的额度不追扣，不形成欠额。
type Reclaim struct {
	// AmountCents 是这次退款的金额；OutstandingCents 是这次退款之前还没退的金额（实付减去已退）；PaidCents 是实付。
	AmountCents      int64
	OutstandingCents int64
	PaidCents        int64
	RevokesAccess    bool
}

func (r Reclaim) valid() bool {
	return r.AmountCents > 0 && r.AmountCents <= r.OutstandingCents && r.OutstandingCents <= r.PaidCents
}

// full 报告这次退款之后是否已经全额退款。
func (r Reclaim) full() bool { return r.AmountCents == r.OutstandingCents }

// revokes 报告按策略 p，档位、功能开关要不要收回。
func (r Reclaim) revokes(p RefundPolicy) bool {
	return r.RevokesAccess || (r.full() && p == RefundRevoke)
}

// bucket 是按策略 p 处理一个额度桶的结果：新的剩余量，或者整个收回。
func (r Reclaim) bucket(p RefundPolicy, b *Bucket) (remaining int64, revoke bool) {
	if r.RevokesAccess {
		return b.Remaining, true
	}
	switch p {
	case RefundRevokeRemaining:
		return b.Remaining, r.full()
	case RefundProrate:
		if r.full() {
			return b.Remaining, true
		}
		return b.Remaining - mulDivCeil(b.Remaining, r.AmountCents, r.OutstandingCents), false
	case RefundRevokeRefunded:
		if r.full() {
			return b.Remaining, true
		}
		return max(b.Remaining-mulDivCeil(b.Granted, r.AmountCents, r.PaidCents), 0), false
	}
	return b.Remaining, false
}

// mulDivCeil 是 a × b ÷ c 向上取整，要求 0 ≤ a、0 ≤ b ≤ c、c > 0：结果不超过 a，中间的乘积用 128 位算，不会溢出。
func mulDivCeil(a, b, c int64) int64 {
	q, rem := mulDiv(a, b, c)
	if rem > 0 {
		q++
	}
	return q
}

// mulDivFloor 是 a × b ÷ c 向下取整，条件同 mulDivCeil。
func mulDivFloor(a, b, c int64) int64 {
	q, _ := mulDiv(a, b, c)
	return q
}

func mulDiv(a, b, c int64) (int64, uint64) {
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	q, rem := bits.Div64(hi, lo, uint64(c))
	return int64(q), rem
}

// reclaim 按一次退款收回订单发放的权益，必须在记下退款成功的同一个事务里调用（授予的收回走 reclaimSource）。要收回的时段截到现在（已经过去的部分
// 不改），还没开始的删除；周期额度的发放计划随卡停发；依附在被收回的卡上的升级联动收回（reclaimDependents）；之后把
// 用户还没开始的时长重新接到链上（replacePending），被收回的卡留下的空档由后面的卡补上。
func (s *Service) reclaim(ctx context.Context, o *Order, r Reclaim, refundID string) error {
	if !r.valid() {
		return fmt.Errorf("billing: invalid reclaim %+v for order %s", r, o.ID)
	}
	p, err := s.catalog.GetProduct(ctx, o.ProductID)
	if err != nil {
		return err
	}
	return s.reclaimSource(ctx, o.source(), p, r, events.ReasonRefund, "refund", refundID)
}

// reclaimSource 收回一个来源（订单、授予）发放的权益，reason 是权益变化事件的原因。
func (s *Service) reclaimSource(ctx context.Context, src Source, p *Product, r Reclaim, reason, causeType, causeID string) error {
	now := s.now()
	if err := s.entitlements.LockUser(ctx, src.UserID); err != nil {
		return err
	}
	collector := &reclaimCollector{}
	cards, cut, err := s.cutSegments(ctx, src, p, r, now, collector)
	if err != nil {
		return err
	}
	allowances, err := s.endAllowances(ctx, src, p, r, now, collector)
	if err != nil {
		return err
	}
	if err := s.reclaimQuota(ctx, src, p, allowances, r, now, collector); err != nil {
		return err
	}
	if cut {
		keys := entitlementKeys(p)
		for _, card := range cards {
			k, err := s.reclaimDependents(ctx, src.ID, card, now, collector)
			if err != nil {
				return err
			}
			keys = append(keys, k...)
		}
		moved, err := s.replacePending(ctx, src.UserID, now, collector)
		if err != nil {
			return err
		}
		if err := s.refreshEntitlements(ctx, src.UserID, sortKeys(append(keys, moved...)), reason); err != nil {
			return err
		}
	}
	return s.writeReclaimLog(ctx, src, causeType, causeID, collector)
}

// reclaimDependents 收回依附在 card 这张卡上、直接依赖 upgradedID 的升级，并沿依赖继续传递（Ultra 的升级依赖 Max 的
// 升级，Max 的升级依赖 Pro 卡）。每笔升级只收回它在这张卡上的那一段（时段、差额计划和它发的桶），这一段分到的差价按
// 剩余时长折算，由系统发起退款（startSystemRefund）；它在别的卡上的部分不受影响。返回涉及的权益。
func (s *Service) reclaimDependents(ctx context.Context, upgradedID, card string, now time.Time, collector *reclaimCollector) ([]entitlementKey, error) {
	deps, err := s.orders.Dependents(ctx, upgradedID, card)
	if err != nil {
		return nil, err
	}
	var keys []entitlementKey
	for _, d := range deps {
		u, err := s.orders.Lock(ctx, d.OrderID)
		if err != nil {
			return nil, err
		}
		up, err := s.catalog.GetProduct(ctx, u.ProductID)
		if err != nil {
			return nil, err
		}
		share, active, err := s.cutOverlay(ctx, u, up, card, d, now, collector)
		if err != nil {
			return nil, err
		}
		if !active {
			continue
		}
		keys = append(keys, entitlementKeys(up)...)
		if err := s.startSystemRefund(ctx, u, share, "cascade:"+card, "升级所依附的月卡已退款，退回剩余时长的差价"); err != nil {
			return nil, err
		}
		k, err := s.reclaimDependents(ctx, u.ID, card, now, collector)
		if err != nil {
			return nil, err
		}
		keys = append(keys, k...)
	}
	return keys, nil
}

// cutOverlay 收回升级订单 u 在 card 这张卡上的一段：时段截到 now（还没开始的删除），差额计划停发，它发的桶剩余作废。
// 返回这一段按剩余时长折算的差价，和这一段在收回前是否还有效（已经收回过的什么也不做）。
func (s *Service) cutOverlay(ctx context.Context, u *Order, up *Product, card string, d OrderUpgrade, now time.Time, collector *reclaimCollector) (int64, bool, error) {
	segs, err := s.entitlements.SegmentsBySource(ctx, SourceOrder, u.ID)
	if err != nil {
		return 0, false, err
	}
	var share int64
	active := false
	for _, seg := range segs {
		if seg.CardID != card || seg.EndsAt == nil || !seg.EndsAt.After(now) {
			continue
		}
		if seg.Type == EntitlementTier {
			active = true
			share = d.AmountCents
			if !seg.StartsAt.After(now) {
				share = mulDivFloor(d.AmountCents, seg.EndsAt.Sub(now).Microseconds(), seg.EndsAt.Sub(seg.StartsAt).Microseconds())
			}
		}
		if seg.StartsAt.After(now) {
			err = s.entitlements.DeleteSegment(ctx, seg.ID)
		} else {
			err = s.entitlements.EndSegment(ctx, seg.ID, now)
		}
		if err != nil {
			return 0, false, err
		}
		if seg.StartsAt.After(now) {
			collector.segment("segment_deleted", seg, seg.EndsAt)
		} else {
			collector.segment("segment_ended", seg, &now)
		}
	}
	if !active {
		return 0, false, nil
	}
	as, err := s.quota.AllowancesBySource(ctx, SourceOrder, u.ID)
	if err != nil {
		return 0, false, err
	}
	var ids []string
	for _, a := range as {
		if a.CardID != card {
			continue
		}
		ids = append(ids, a.ID)
		before := *a
		switch {
		case a.AnchorAt.After(now):
			err = s.quota.DeleteAllowance(ctx, a.ID)
		case a.EndsAt.After(now):
			a.EndsAt = now
			err = s.quota.SaveAllowance(ctx, a)
		}
		if err != nil {
			return 0, false, err
		}
		switch {
		case before.AnchorAt.After(now):
			collector.allowance("allowance_deleted", &before, before.EndsAt)
		case before.EndsAt.After(now):
			collector.allowance("allowance_ended", &before, now)
		}
	}
	if len(ids) == 0 {
		return share, true, nil
	}
	if err := s.lockQuotaAccounts(ctx, u.UserID, up); err != nil {
		return 0, false, err
	}
	buckets, err := s.quota.BucketsBySources(ctx, SourceAllowance, ids)
	if err != nil {
		return 0, false, err
	}
	for _, b := range buckets {
		if b.RevokedAt == nil && b.Remaining > 0 {
			if err := s.quota.RevokeBucket(ctx, b.ID, now); err != nil {
				return 0, false, err
			}
			collector.bucket("bucket_revoked", b, b.Remaining)
		}
	}
	return share, true, nil
}

// lockQuotaAccounts 按 key 排序锁住商品涉及的全部 (用户, 额度 key)。
func (s *Service) lockQuotaAccounts(ctx context.Context, userID string, p *Product) error {
	var keys []string
	for _, g := range p.Grants {
		if g.Type == GrantQuota {
			keys = append(keys, g.Key)
		}
	}
	slices.Sort(keys)
	for _, k := range slices.Compact(keys) {
		if err := s.quota.LockAccount(ctx, userID, k); err != nil {
			return err
		}
	}
	return nil
}

// cutSegments 收回来源的时段：已经开始的截到 now，还没开始的删除。返回档位时段被收回的那些卡（卡本身，或升级时段依附的
// 卡），和是否改动了时段。
func (s *Service) cutSegments(ctx context.Context, src Source, p *Product, r Reclaim, now time.Time, collector *reclaimCollector) ([]string, bool, error) {
	segs, err := s.entitlements.SegmentsBySource(ctx, src.Type, src.ID)
	if err != nil {
		return nil, false, err
	}
	var cards []string
	cut := false
	for _, seg := range segs {
		g := p.grantFor(seg)
		if g == nil {
			return nil, false, fmt.Errorf("billing: segment %s has no matching grant on product %s", seg.ID, p.Code)
		}
		if !r.revokes(g.OnRefund) {
			continue
		}
		switch {
		case seg.StartsAt.After(now):
			err = s.entitlements.DeleteSegment(ctx, seg.ID)
		case seg.EndsAt == nil || seg.EndsAt.After(now):
			err = s.entitlements.EndSegment(ctx, seg.ID, now)
		default:
			continue
		}
		if err != nil {
			return nil, false, err
		}
		if seg.StartsAt.After(now) {
			collector.segment("segment_deleted", seg, seg.EndsAt)
		} else {
			collector.segment("segment_ended", seg, &now)
		}
		cut = true
		if seg.Type == EntitlementTier {
			cards = append(cards, cmp.Or(seg.CardID, seg.SourceID))
		}
	}
	return cards, cut, nil
}

// endAllowances 在卡的档位被收回时停掉它的周期额度：还没开始的计划删除，已经开始的结束在 now（当前周期已经发出的桶由
// 额度的退款策略处理）。返回来源的全部计划 ID（含删除的），用来找它们发过的桶。
func (s *Service) endAllowances(ctx context.Context, src Source, p *Product, r Reclaim, now time.Time, collector *reclaimCollector) ([]string, error) {
	as, err := s.quota.AllowancesBySource(ctx, src.Type, src.ID)
	if err != nil {
		return nil, err
	}
	tier := p.tierGrant()
	stop := tier != nil && r.revokes(tier.OnRefund)
	ids := make([]string, 0, len(as))
	for _, a := range as {
		ids = append(ids, a.ID)
		before := *a
		switch {
		case !stop:
		case a.AnchorAt.After(now):
			err = s.quota.DeleteAllowance(ctx, a.ID)
		case a.EndsAt.After(now):
			a.EndsAt = now
			err = s.quota.SaveAllowance(ctx, a)
		}
		if err != nil {
			return nil, err
		}
		if stop {
			switch {
			case before.AnchorAt.After(now):
				collector.allowance("allowance_deleted", &before, before.EndsAt)
			case before.EndsAt.After(now):
				collector.allowance("allowance_ended", &before, now)
			}
		}
	}
	return ids, nil
}

// reclaimQuota 按额度的退款策略处理来源发过的桶：一次性的桶直接属于订单，周期额度的桶属于它的发放计划。
func (s *Service) reclaimQuota(ctx context.Context, src Source, p *Product, allowances []string, r Reclaim, now time.Time, collector *reclaimCollector) error {
	if err := s.lockQuotaAccounts(ctx, src.UserID, p); err != nil {
		return err
	}
	buckets, err := s.quota.BucketsBySources(ctx, src.Type, []string{src.ID})
	if err != nil {
		return err
	}
	if len(allowances) > 0 {
		periodic, err := s.quota.BucketsBySources(ctx, SourceAllowance, allowances)
		if err != nil {
			return err
		}
		buckets = append(buckets, periodic...)
	}
	for _, b := range buckets {
		if b.RevokedAt != nil || b.Remaining == 0 {
			continue
		}
		if b.Kind == BucketBonus && p.quotaKey(b.Key) == nil {
			if err := s.quota.LockAccount(ctx, src.UserID, b.Key); err != nil {
				return err
			}
		}
		policy := RefundRevokeRemaining // 优惠赠送的桶不在商品的 grants 里，全额退款时作废剩余
		if b.Kind != BucketBonus {
			g := p.quotaGrantFor(b)
			if g == nil {
				return fmt.Errorf("billing: bucket %s has no matching grant on product %s", b.ID, p.Code)
			}
			policy = g.OnRefund
		}
		remaining, revoke := r.bucket(policy, b)
		previous := b.Remaining
		switch {
		case revoke:
			err = s.quota.RevokeBucket(ctx, b.ID, now)
		case remaining != b.Remaining:
			err = s.quota.SetBucketRemaining(ctx, b.ID, remaining)
		}
		if err != nil {
			return err
		}
		if revoke {
			collector.bucket("bucket_revoked", b, previous)
		} else if remaining != previous {
			collector.bucket("bucket_reduced", b, remaining)
		}
	}
	return nil
}

// replacePending 把用户还没开始的时长按原来的先后（开始时间）重新接到链上，用的是入账同一套计算（placeCard、placeFeature），
// 所以结果等于被收回的那笔从没买过。每张卡只重建前移前还在的时段和发放计划（cardParts）：按退款策略保留了一部分的卡，
// 已经收回的部分不能因为前移而复活。还没开始的时长没有生效过、也还没发过额度，重排只改时间：先删掉全部还没开始的时段和
// 它们的发放计划，再按原来的先后逐个接上，否则排在后面、还在原位的卡会被当成链尾。依附在卡上的升级（时段、差额计划、
// order_upgrades 的窗口）跟着卡一起挪。订阅的时段不接链，不参与。返回涉及的权益。
func (s *Service) replacePending(ctx context.Context, userID string, now time.Time, collector *reclaimCollector) ([]entitlementKey, error) {
	segs, err := s.entitlements.PendingSegments(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	type unit struct {
		src     Source
		p       *Product
		feature *Grant     // 消耗型商品上带时长的功能开关；为空表示整张卡
		parts   *cardParts // 整张卡里仍然有效的部分
	}
	var units []*unit
	var keys []entitlementKey
	cards := map[string]*unit{}
	loaded := map[string]unit{}
	overlays := map[string][]*Segment{} // 卡 → 依附在它上面的升级时段
	for _, seg := range segs {
		if !seg.SourceType.chains() {
			continue
		}
		keys = append(keys, entitlementKey{seg.Type, seg.Name})
		if err := s.entitlements.DeleteSegment(ctx, seg.ID); err != nil {
			return nil, err
		}
		if seg.CardID != "" {
			overlays[seg.CardID] = append(overlays[seg.CardID], seg)
			continue
		}
		u, ok := loaded[seg.SourceID]
		if !ok {
			if u.src, u.p, err = s.loadSource(ctx, seg.SourceType, seg.SourceID); err != nil {
				return nil, err
			}
			loaded[seg.SourceID] = u
		}
		if !u.p.Kind.timed() {
			if u.feature = u.p.grantFor(seg); u.feature == nil || u.feature.Duration == "" {
				return nil, fmt.Errorf("billing: pending segment %s is not a timed grant of product %s", seg.ID, u.p.Code)
			}
			units = append(units, &u)
			continue
		}
		card, ok := cards[seg.SourceID]
		if !ok {
			u.parts = &cardParts{segments: map[entitlementKey]bool{}, quota: map[string]bool{}}
			card = &u
			cards[seg.SourceID] = card
			units = append(units, card)
		}
		card.parts.segments[entitlementKey{seg.Type, seg.Name}] = true
	}
	diffs := map[string][]*Allowance{} // 卡 → 依附在它上面的差额计划
	for _, u := range units {
		if u.feature != nil {
			continue
		}
		as, err := s.pendingAllowances(ctx, u.src.Type, u.src.ID, "", now)
		if err != nil {
			return nil, err
		}
		for _, a := range as {
			u.parts.quota[a.Key] = true
			if err := s.quota.DeleteAllowance(ctx, a.ID); err != nil {
				return nil, err
			}
			collector.allowance("allowance_deleted", a, a.EndsAt)
		}
		for _, seg := range overlays[u.src.ID] {
			if seg.Type != EntitlementTier {
				continue
			}
			as, err := s.pendingAllowances(ctx, SourceOrder, seg.SourceID, u.src.ID, now)
			if err != nil {
				return nil, err
			}
			for _, a := range as {
				if err := s.quota.DeleteAllowance(ctx, a.ID); err != nil {
					return nil, err
				}
				collector.allowance("allowance_deleted", a, a.EndsAt)
			}
			diffs[u.src.ID] = append(diffs[u.src.ID], as...)
		}
	}
	for _, u := range units {
		if u.feature != nil {
			if err := s.placeFeature(ctx, u.src, u.p, *u.feature, now); err != nil {
				return nil, err
			}
			continue
		}
		start, end, err := s.placeCard(ctx, u.src, u.p, u.parts, now)
		if err != nil {
			return nil, err
		}
		if err := s.moveOverlays(ctx, u.src.ID, overlays[u.src.ID], diffs[u.src.ID], start, end, now, collector); err != nil {
			return nil, err
		}
		delete(overlays, u.src.ID)
	}
	for _, original := range segs {
		if original.CardID != "" {
			continue
		}
		current, err := s.entitlements.SegmentsBySource(ctx, original.SourceType, original.SourceID)
		if err != nil {
			return nil, err
		}
		for _, moved := range current {
			if moved.CardID == "" && moved.Type == original.Type && moved.Name == original.Name && !moved.StartsAt.Before(now) {
				collector.add(ReclaimItem{Kind: "segment_moved", ID: original.ID, ReplacementID: moved.ID, Type: moved.Type, Name: moved.Name, StartsAt: &moved.StartsAt, EndsAt: moved.EndsAt})
				break
			}
		}
	}
	for card := range overlays {
		return nil, fmt.Errorf("billing: pending upgrade segments on card %s whose card is not pending", card)
	}
	return keys, nil
}

// pendingAllowances 是来源 sourceID 依附在 card 上（card 为空时是来源自己的）、还没开始的发放计划；已经开始的说明数据
// 不一致（还没开始的卡不会有已经开始的计划），报错。
func (s *Service) pendingAllowances(ctx context.Context, typ SourceType, sourceID, card string, now time.Time) ([]*Allowance, error) {
	as, err := s.quota.AllowancesBySource(ctx, typ, sourceID)
	if err != nil {
		return nil, err
	}
	var out []*Allowance
	for _, a := range as {
		if a.CardID != card {
			continue
		}
		if !a.AnchorAt.After(now) {
			return nil, fmt.Errorf("billing: allowance %s of a pending card has already started", a.ID)
		}
		out = append(out, a)
	}
	return out, nil
}

// moveOverlays 把依附在卡上的升级挪到卡新的起止：时段原样重新插入，差额计划按新的锚点重建，order_upgrades 的窗口一起改。
func (s *Service) moveOverlays(ctx context.Context, card string, segs []*Segment, diffs []*Allowance, start, end, now time.Time, collector *reclaimCollector) error {
	for _, seg := range segs {
		moved := *seg
		moved.ID, moved.StartsAt, moved.EndsAt = newID(), start, &end
		if err := s.entitlements.InsertSegment(ctx, &moved); err != nil {
			return err
		}
		collector.add(ReclaimItem{Kind: "segment_moved", ID: seg.ID, ReplacementID: moved.ID, Type: moved.Type, Name: moved.Name, CardID: moved.CardID, StartsAt: &moved.StartsAt, EndsAt: moved.EndsAt})
	}
	for _, a := range diffs {
		src := Source{Type: a.SourceType, ID: a.SourceID, UserID: a.UserID}
		if err := s.startDiffAllowance(ctx, src, card, Grant{Key: a.Key, Per: a.Per}, a.Amount, start, end, now); err != nil {
			return err
		}
	}
	if len(segs) == 0 {
		return nil
	}
	return s.orders.MoveUpgrades(ctx, card, start, end)
}

// loadSource 读出时段来源对应的发放来源和商品：订单或授予。
func (s *Service) loadSource(ctx context.Context, typ SourceType, id string) (Source, *Product, error) {
	var src Source
	var productID string
	switch typ {
	case SourceOrder:
		o, err := s.orders.Get(ctx, id)
		if err != nil {
			return Source{}, nil, err
		}
		src, productID = o.source(), o.ProductID
	case SourceAward:
		a, err := s.awards.GetAward(ctx, id)
		if err != nil {
			return Source{}, nil, err
		}
		src, productID = a.source(), a.ProductID
	default:
		return Source{}, nil, fmt.Errorf("billing: cannot re-place segments of source %s %s", typ, id)
	}
	p, err := s.catalog.GetProduct(ctx, productID)
	if err != nil {
		return Source{}, nil, err
	}
	return src, p, nil
}

// quotaKey 是商品上这个 key 的任一额度 grant，没有时为 nil。
func (p *Product) quotaKey(key string) *Grant {
	for i, g := range p.Grants {
		if g.Type == GrantQuota && g.Key == key {
			return &p.Grants[i]
		}
	}
	return nil
}

// tierGrant 是商品的档位 grant，没有时为 nil。
func (p *Product) tierGrant() *Grant {
	for i := range p.Grants {
		if p.Grants[i].Type == GrantTier {
			return &p.Grants[i]
		}
	}
	return nil
}

// grantFor 是写出这个时段的 grant：档位按档位组，功能开关按 key。
func (p *Product) grantFor(seg *Segment) *Grant {
	for i, g := range p.Grants {
		if (seg.Type == EntitlementTier && g.Type == GrantTier && g.Group == seg.Name) ||
			(seg.Type == EntitlementFeature && g.Type == GrantFeature && g.Key == seg.Name) {
			return &p.Grants[i]
		}
	}
	return nil
}

// quotaGrantFor 是发出这个桶的额度 grant：周期额度的桶（含升级的差额）对应带 per 的 grant；授予的一次性额度（award）
// 对应这个 key 的任一一次性 grant（授予收回时一律作废，用不到它的策略）；其余按 key 和种类。
func (p *Product) quotaGrantFor(b *Bucket) *Grant {
	for i, g := range p.Grants {
		if g.Type == GrantQuota && g.Key == b.Key && (g.Per != "") == (b.Kind == BucketPeriod) && (g.Per != "" || g.Kind == b.Kind || b.Kind == BucketAward) {
			return &p.Grants[i]
		}
	}
	return nil
}
