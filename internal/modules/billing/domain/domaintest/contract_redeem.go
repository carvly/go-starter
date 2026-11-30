package domaintest

import (
	"context"
	"testing"

	"app.local/internal/modules/billing/domain"
)

// redeemContract 锁住兑换码的读写：码只能从 unused 兑换一次；每人限一个的记录主键冲突即已兑换；作废批次只作废没兑换的码，
// 作废单个码返回作废前的状态。
func redeemContract(t *testing.T, s Stores) {
	ctx := t.Context()
	b := &domain.RedeemBatch{
		ID: id(), Name: "渠道卡密", Purpose: domain.RedeemDistribution, ProductID: id(), Quantity: 2, CodeCount: 3, OncePerUser: true,
		StartsAt: ptr(base), ExpiresAt: ptr(base.AddDate(0, 1, 0)), SettlePriceCents: 1000, SettleCurrency: "CNY",
		Status: domain.RedeemBatchActive, CreatedBy: id(),
	}
	hashes := []string{"h1-" + id(), "h2-" + id(), "h3-" + id()}
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error { return s.Redeem.CreateRedeemBatch(ctx, b, hashes) }))
	got, err := s.Redeem.GetRedeemBatch(ctx, b.ID)
	check(t, err)
	same(t, "批次", b, got)
	_, err = s.Redeem.GetRedeemBatch(ctx, id())
	wantErr(t, err, domain.ErrRedeemBatchNotFound)

	user := id()
	c, err := s.Redeem.ClaimRedeemCode(ctx, hashes[0], user, base)
	check(t, err)
	if c.Status != domain.RedeemCodeRedeemed || c.RedeemedBy != user || !c.RedeemedAt.Equal(base) || c.BatchID != b.ID {
		t.Fatalf("兑换：%+v", c)
	}
	_, err = s.Redeem.ClaimRedeemCode(ctx, hashes[0], id(), base)
	wantErr(t, err, domain.ErrRedeemCodeInvalid)
	_, err = s.Redeem.ClaimRedeemCode(ctx, "missing", user, base)
	wantErr(t, err, domain.ErrRedeemCodeInvalid)
	award := id()
	check(t, s.Redeem.SetRedeemCodeAward(ctx, hashes[0], award))
	c, err = s.Redeem.GetRedeemCode(ctx, hashes[0])
	check(t, err)
	if c.AwardID != award {
		t.Fatalf("授予：%+v", c)
	}
	_, err = s.Redeem.GetRedeemCode(ctx, "missing")
	wantErr(t, err, domain.ErrRedeemCodeInvalid)

	first, err := s.Redeem.InsertRedeemClaim(ctx, b.ID, user)
	check(t, err)
	again, err := s.Redeem.InsertRedeemClaim(ctx, b.ID, user)
	check(t, err)
	if !first || again {
		t.Fatalf("每人限一个：%v %v", first, again)
	}

	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		before, err := s.Redeem.VoidRedeemCode(ctx, hashes[1])
		if err != nil {
			return err
		}
		if before.Status != domain.RedeemCodeUnused {
			t.Fatalf("返回作废前的状态：%+v", before)
		}
		return s.Redeem.VoidRedeemBatch(ctx, b.ID)
	}))
	for i, want := range []domain.RedeemCodeStatus{domain.RedeemCodeRedeemed, domain.RedeemCodeVoided, domain.RedeemCodeVoided} {
		c, err := s.Redeem.GetRedeemCode(ctx, hashes[i])
		check(t, err)
		if c.Status != want {
			t.Fatalf("码 %d 状态 %s，want %s", i, c.Status, want)
		}
	}
	got, err = s.Redeem.GetRedeemBatch(ctx, b.ID)
	check(t, err)
	if got.Status != domain.RedeemBatchVoided {
		t.Fatalf("批次作废：%+v", got)
	}
	check(t, s.UoW.Run(ctx, func(ctx context.Context) error {
		wantErr(t, s.Redeem.VoidRedeemBatch(ctx, id()), domain.ErrRedeemBatchNotFound)
		_, err := s.Redeem.VoidRedeemCode(ctx, "missing")
		wantErr(t, err, domain.ErrRedeemCodeInvalid)
		return nil
	}))
	awards, err := s.Redeem.RedeemedAwards(ctx, b.ID)
	check(t, err)
	if len(awards) != 1 || awards[0] != award {
		t.Fatalf("已兑换的授予：%v", awards)
	}
}
