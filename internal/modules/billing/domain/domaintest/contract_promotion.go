package domaintest

import (
	"context"
	"testing"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
)

func validPromotion(code string) *domain.Promotion {
	return &domain.Promotion{
		ID: id(), Name: "首月八折", Code: code, ProductIDs: []string{id(), id()},
		Discount:   domain.Discount{Type: domain.DiscountAmount, AmountCents: 1000},
		Conditions: domain.Conditions{MinLevel: 2, Platforms: []string{"web"}, Rules: []string{"new_user"}},
		TotalLimit: 2, OncePerUser: true, StartsAt: ptr(base), EndsAt: ptr(base.AddDate(0, 1, 0)), Status: domain.PromotionActive, Version: 1,
	}
}

// promotionContract 锁住优惠的读写和占用：名额用条件更新判断，每人一次由唯一索引保证，释放后名额和每人一次都还回去；关单后
// 才支付的重新占用名额（不看上限），但每人一次已经用在别的订单上时不核销。
func promotionContract(t *testing.T, s Stores) {
	ctx := t.Context()
	p := validPromotion("LIVE")
	check(t, s.Promotions.CreatePromotion(ctx, p))
	got, err := s.Promotions.GetPromotion(ctx, p.ID)
	check(t, err)
	same(t, "优惠", p, got)
	byCode, err := s.Promotions.PromotionByCode(ctx, "LIVE")
	check(t, err)
	same(t, "按码找", p, byCode)
	wantErr(t, s.Promotions.CreatePromotion(ctx, validPromotion("LIVE")), domain.ErrPromotionCodeTaken)
	_, err = s.Promotions.PromotionByCode(ctx, "")
	wantErr(t, err, domain.ErrPromotionNotFound)
	_, err = s.Promotions.GetPromotion(ctx, id())
	wantErr(t, err, domain.ErrPromotionNotFound)

	auto := validPromotion("")
	auto.Conditions, auto.StartsAt, auto.EndsAt = domain.Conditions{}, nil, nil
	check(t, s.Promotions.CreatePromotion(ctx, auto))
	check(t, s.Promotions.CreatePromotion(ctx, validPromotion("")))
	off := validPromotion("")
	off.Status = domain.PromotionDisabled
	check(t, s.Promotions.CreatePromotion(ctx, off))
	autos, err := s.Promotions.AutoPromotions(ctx)
	check(t, err)
	if len(autos) != 2 || autos[0].ID != auto.ID {
		t.Fatalf("自动适用的：active、没有码，按创建先后：%d", len(autos))
	}
	same(t, "没有条件、没有时间窗", auto, autos[0])
	allRequest, _ := page.New(1, 20)
	all, err := s.Promotions.ListPromotions(ctx, domain.PromotionFilter{}, allRequest)
	check(t, err)
	if len(all.Items) != 4 || all.Items[0].ID != off.ID {
		t.Fatalf("后台列表按创建时间倒序：%d", len(all.Items))
	}
	withCode, err := s.Promotions.ListPromotions(ctx, domain.PromotionFilter{HasCode: ptr(true)}, allRequest)
	check(t, err)
	automatic, err := s.Promotions.ListPromotions(ctx, domain.PromotionFilter{HasCode: ptr(false)}, allRequest)
	check(t, err)
	disabled, err := s.Promotions.ListPromotions(ctx, domain.PromotionFilter{Status: []domain.PromotionStatus{domain.PromotionDisabled}}, allRequest)
	check(t, err)
	if withCode.Total != 1 || withCode.Items[0].ID != p.ID || automatic.Total != 3 || disabled.Total != 1 || disabled.Items[0].ID != off.ID {
		t.Fatalf("后台优惠筛选：%+v %+v %+v", withCode, automatic, disabled)
	}

	got.Name, got.TotalLimit = "改名", 3
	check(t, s.Promotions.UpdatePromotion(ctx, got))
	if got.Version != 2 {
		t.Fatalf("版本：%d", got.Version)
	}
	stale := *got
	stale.Version = 1
	wantErr(t, s.Promotions.UpdatePromotion(ctx, &stale), domain.ErrPromotionConflict)
	missing := validPromotion("")
	wantErr(t, s.Promotions.UpdatePromotion(ctx, missing), domain.ErrPromotionNotFound)

	user := id()
	reserve := func(order string, limit int64) error {
		return s.UoW.Run(ctx, func(ctx context.Context) error {
			return s.Promotions.ReservePromotion(ctx, &domain.Redemption{OrderID: order, PromotionID: p.ID, UserID: user, OncePerUser: true, Status: domain.RedemptionReserved}, limit)
		})
	}
	o1, o2, o3 := id(), id(), id()
	check(t, reserve(o1, 3))
	wantErr(t, reserve(o2, 3), domain.ErrPromotionUsed)
	used, err := s.Promotions.UsedPromotions(ctx, user)
	check(t, err)
	if len(used) != 1 || used[0] != p.ID {
		t.Fatalf("占用着的：%v", used)
	}
	run := func(fn func(ctx context.Context) error) { check(t, s.UoW.Run(ctx, fn)) }
	run(func(ctx context.Context) error { return s.Promotions.ReleaseRedemption(ctx, o1) })
	run(func(ctx context.Context) error { return s.Promotions.ReleaseRedemption(ctx, id()) })
	if got, _ := s.Promotions.GetPromotion(ctx, p.ID); got.Used != 0 {
		t.Fatalf("释放后名额还回去：%d", got.Used)
	}
	check(t, reserve(o2, 1))
	other := &domain.Redemption{OrderID: o3, PromotionID: p.ID, UserID: id(), Status: domain.RedemptionReserved}
	wantErr(t, s.UoW.Run(ctx, func(ctx context.Context) error { return s.Promotions.ReservePromotion(ctx, other, 1) }), domain.ErrPromotionExhausted)
	// 总次数超出 int32 范围（列是 BIGINT）也能预占。
	o4 := id()
	run(func(ctx context.Context) error {
		return s.Promotions.ReservePromotion(ctx, &domain.Redemption{OrderID: o4, PromotionID: p.ID, UserID: id(), Status: domain.RedemptionReserved}, 1<<31+1)
	})
	run(func(ctx context.Context) error { return s.Promotions.ReleaseRedemption(ctx, o4) })

	var got2 *domain.Redemption
	consume := func(order string) bool {
		run(func(ctx context.Context) error {
			var err error
			got2, err = s.Promotions.ConsumeRedemption(ctx, order)
			return err
		})
		return got2 != nil
	}
	if !consume(o2) {
		t.Fatal("核销")
	}
	if got2.OrderID != o2 || got2.PromotionID != p.ID || got2.Status != domain.RedemptionConsumed {
		t.Fatalf("核销返回占用：%+v", got2)
	}
	if consume(o2) || consume(id()) {
		t.Fatal("核销一次，没有占用的不核销")
	}
	if consume(o1) {
		t.Fatal("每人一次已经用在 o2 上，关单后才支付的 o1 不再核销")
	}
	if got, _ := s.Promotions.GetPromotion(ctx, p.ID); got.Used != 1 {
		t.Fatalf("没核销的不占名额：%d", got.Used)
	}
}
