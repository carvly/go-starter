package domain_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
)

func (e *env) redeemBatch(p *domain.Product, count int, oncePerUser bool) (*domain.RedeemBatch, []string) {
	e.t.Helper()
	b, codes, err := e.svc.CreateRedeemBatch(e.t.Context(), domain.RedeemBatchInput{
		Name: "渠道卡密", Purpose: domain.RedeemDistribution, Level: p.Level, Duration: p.Duration, CodeCount: count, OncePerUser: oncePerUser, StaffID: newUser(),
	})
	if err != nil {
		e.t.Fatalf("CreateRedeemBatch: %v", err)
	}
	return b, codes
}

// 兑换码兑换得到一份授予（批次的级别 + 时长）；输入忽略大小写、空格、连字符，O 当 0、I/L 当 1。一个码只能兑换一次：
// 自己再兑换提示已兑换，别人兑换提示无效（不暴露码是否存在）。
func TestRedeem_GrantsOnce(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(proMonthCard())
	b, codes := e.redeemBatch(p, 2, false)
	if len(codes) != 2 || len(codes[0]) != 19 || codes[0][4] != '-' {
		t.Fatalf("XXXX-XXXX-XXXX-XXXX：%v", codes)
	}
	user, other := newUser(), newUser()
	typed := strings.NewReplacer("-", " ", "0", "o", "1", "l").Replace(strings.ToLower(codes[0]))
	a, err := e.svc.Redeem(ctx, user, typed, webClient)
	if err != nil {
		t.Fatal(err)
	}
	if a.Source != domain.AwardRedeem || a.SourceRef != b.ID || e.level(user) != 2 {
		t.Fatalf("兑换：%+v", a)
	}
	_, err = e.svc.Redeem(ctx, user, codes[0], webClient)
	wantIs(t, err, domain.ErrRedeemCodeUsed)
	_, err = e.svc.Redeem(ctx, other, codes[0], webClient)
	wantIs(t, err, domain.ErrRedeemCodeInvalid)
	_, err = e.svc.Redeem(ctx, other, "AAAA-BBBB-CCCC-DDDD", webClient)
	wantIs(t, err, domain.ErrRedeemCodeInvalid)
	_, err = e.svc.Redeem(ctx, other, "short", webClient)
	wantIs(t, err, domain.ErrRedeemCodeInvalid)
	_, err = e.svc.Redeem(ctx, other, codes[1], domain.ClientContext{Platform: "ios"})
	wantIs(t, err, domain.ErrRedeemUnavailable)
}

// 每人限一个的批次：同一用户兑换第二个码失败（事务回滚后这个码仍然可用，由 Postgres 上的集成测试验证）。
func TestRedeem_OncePerUser(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	_, codes := e.redeemBatch(e.product(proMonthCard()), 2, true)
	user := newUser()
	if _, err := e.svc.Redeem(ctx, user, codes[0], webClient); err != nil {
		t.Fatal(err)
	}
	_, err := e.svc.Redeem(ctx, user, codes[1], webClient)
	wantIs(t, err, domain.ErrRedeemLimitReached)
}

// 批次有效期外、作废后都不能兑换；作废时可以选择收回已兑换的授予。
func TestRedeem_WindowAndVoid(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(proMonthCard())
	start := e.clock.Add(time.Hour)
	_, codes, err := e.svc.CreateRedeemBatch(ctx, domain.RedeemBatchInput{
		Name: "活动", Purpose: domain.RedeemCampaign, Level: p.Level, Duration: p.Duration, CodeCount: 3, StartsAt: &start,
	})
	if err != nil {
		t.Fatal(err)
	}
	user := newUser()
	_, err = e.svc.Redeem(ctx, user, codes[0], webClient)
	wantIs(t, err, domain.ErrRedeemCodeInvalid)
	e.advance(2 * time.Hour)
	if _, err := e.svc.Redeem(ctx, user, codes[0], webClient); err != nil {
		t.Fatal(err)
	}

	if err := e.svc.VoidRedeemCode(ctx, codes[1], false, newUser(), "泄露"); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.Redeem(ctx, newUser(), codes[1], webClient)
	wantIs(t, err, domain.ErrRedeemCodeInvalid)

	if err := e.svc.VoidRedeemCode(ctx, codes[0], true, newUser(), "退货"); err != nil {
		t.Fatal(err)
	}
	if lvl := e.level(user); lvl != 0 {
		t.Fatalf("作废已兑换的码并收回：%d", lvl)
	}
}

func TestRedeem_VoidBatchRevokes(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	b, codes := e.redeemBatch(e.product(proMonthCard()), 2, false)
	user := newUser()
	if _, err := e.svc.Redeem(ctx, user, codes[0], webClient); err != nil {
		t.Fatal(err)
	}
	staff := newUser()
	if err := e.svc.VoidRedeemBatch(ctx, b.ID, true, staff, "渠道违约"); err != nil {
		t.Fatal(err)
	}
	if lvl := e.level(user); lvl != 2 || len(e.pub.AwardRevokes) != 1 {
		t.Fatalf("作废请求只入队，不在请求里收回：%d %+v", lvl, e.pub.AwardRevokes)
	}
	task := e.pub.AwardRevokes[0]
	if err := e.svc.RevokeAwardFromBatch(ctx, task.AwardID, task.BatchID, task.StaffID, task.Reason); err != nil {
		t.Fatal(err)
	}
	if lvl := e.level(user); lvl != 0 {
		t.Fatalf("任务收回已兑换的：%d", lvl)
	}
	if err := e.svc.RevokeAwardFromBatch(ctx, task.AwardID, task.BatchID, task.StaffID, task.Reason); err != nil {
		t.Fatal(err)
	}
	_, err := e.svc.Redeem(ctx, newUser(), codes[1], webClient)
	wantIs(t, err, domain.ErrRedeemCodeInvalid)
	got, err := e.svc.RedeemBatchDetail(ctx, b.ID)
	if err != nil || got.Batch.Status != domain.RedeemBatchVoided || got.Batch.VoidedBy != staff || got.Stats.Redeemed != 1 || got.Stats.Revoked != 1 {
		t.Fatalf("批次进度：%+v %v", got, err)
	}
	var revoked []*domain.MembershipChange
	for _, c := range e.store.Changes() {
		if c.SourceID == task.AwardID && c.Kind == domain.ChangeRevoked {
			revoked = append(revoked, c)
		}
	}
	if len(revoked) != 1 || revoked[0].Cause != domain.CauseBatchVoid || revoked[0].CauseID != b.ID {
		t.Fatalf("重复任务不新增记录：%+v", revoked)
	}
}

func TestRedeem_BatchValidation(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	p := e.product(proMonthCard())
	for name, in := range map[string]domain.RedeemBatchInput{
		"没有名称":   {Purpose: domain.RedeemCampaign, Level: p.Level, Duration: p.Duration, CodeCount: 1},
		"用途不合法":  {Name: "x", Purpose: "gift", Level: p.Level, Duration: p.Duration, CodeCount: 1},
		"数量超过上限": {Name: "x", Purpose: domain.RedeemCampaign, Level: p.Level, Duration: p.Duration, CodeCount: 10001},
		"结算价为负":  {Name: "x", Purpose: domain.RedeemCampaign, Level: p.Level, Duration: p.Duration, CodeCount: 1, SettlePriceCents: -1},
		"级别没登记":  {Name: "x", Purpose: domain.RedeemCampaign, Level: 4, Duration: "P1M", CodeCount: 1},
		"时长超过上限": {Name: "x", Purpose: domain.RedeemCampaign, Level: 1, Duration: "P11Y", CodeCount: 1},
	} {
		_, _, err := e.svc.CreateRedeemBatch(ctx, in)
		if err == nil {
			t.Errorf("%s：应当拒绝", name)
		}
	}
}

func TestRedeem_BatchIdempotencyAndHashOperations(t *testing.T) {
	e := newEnv(t)
	p := e.product(proMonthCard())
	in := domain.RedeemBatchInput{Name: "活动码", Purpose: domain.RedeemCampaign, Level: p.Level, Duration: p.Duration, CodeCount: 2, StaffID: newUser(), IdempotencyKey: "batch-1"}
	first, codes, err := e.svc.CreateRedeemBatch(t.Context(), in)
	if err != nil || len(codes) != 2 {
		t.Fatal(err)
	}
	again, replayCodes, err := e.svc.CreateRedeemBatch(t.Context(), in)
	if err != nil || again.ID != first.ID || replayCodes != nil {
		t.Fatalf("重放不返回明文：%+v %v %v", again, replayCodes, err)
	}
	in.CodeCount = 1
	if _, _, err := e.svc.CreateRedeemBatch(t.Context(), in); !errors.Is(err, domain.ErrIdempotencyKeyReused) {
		t.Fatalf("同 Key 换内容 = %v", err)
	}
	lookup, err := e.svc.LookupRedeemCode(t.Context(), strings.ToLower(codes[0]))
	if err != nil || len(lookup.Hash) != 64 || lookup.Status != domain.RedeemCodeUnused {
		t.Fatalf("按明文查状态只返回哈希：%+v %v", lookup, err)
	}
	if err := e.svc.VoidRedeemCodeByHash(t.Context(), lookup.Hash, false, in.StaffID, "泄露"); err != nil {
		t.Fatal(err)
	}
	lookup, err = e.svc.LookupRedeemCode(t.Context(), codes[0])
	if err != nil || lookup.Status != domain.RedeemCodeVoided || lookup.VoidedBy != in.StaffID || lookup.VoidReason != "泄露" {
		t.Fatalf("按哈希作废并记人：%+v %v", lookup, err)
	}
}

func TestRedeem_BatchReplayWithTimesInAnotherZone(t *testing.T) {
	e := newEnv(t)
	p := e.product(proMonthCard())
	starts := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	expires := starts.AddDate(0, 1, 0)
	// 库里读出的时间是本地时区、精确到微秒；请求里的是 UTC，可能带纳秒。同一时刻的重放仍然是同一个请求。
	storedStarts, storedExpires := starts.In(time.Local), expires.In(time.Local)
	in := domain.RedeemBatchInput{Name: "活动码", Purpose: domain.RedeemCampaign, Level: p.Level, Duration: p.Duration, CodeCount: 1, StaffID: newUser(),
		IdempotencyKey: "batch-1", StartsAt: &storedStarts, ExpiresAt: &storedExpires}
	first, _, err := e.svc.CreateRedeemBatch(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	requestExpires := expires.Add(500 * time.Nanosecond)
	in.StartsAt, in.ExpiresAt = &starts, &requestExpires
	again, _, err := e.svc.CreateRedeemBatch(t.Context(), in)
	if err != nil || again.ID != first.ID {
		t.Fatalf("同一时刻的重放返回原批次：%+v %v", again, err)
	}
}
