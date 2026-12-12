package domaintest

import (
	"slices"
	"testing"
	"time"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
)

func validProduct() *domain.Product {
	return &domain.Product{
		ID: id(), Code: "p_" + id()[24:], Kind: domain.ProductMembershipCard, Title: "专业版月卡", Description: "说明",
		Level: 2, Duration: "P1M", Status: domain.ProductActive, Version: 1,
	}
}

// productSearchContract 锁住后台商品列表的筛选语义：关键字匹配编码和名称、不区分大小写、% 和 _ 按字面匹配；按类型、按级别
// 过滤。
func productSearchContract(t *testing.T, s Stores) {
	ctx := t.Context()
	mk := func(code, title string, kind domain.ProductKind, level int) *domain.Product {
		p := validProduct()
		p.Code, p.Title, p.Kind, p.Level = code, title, kind, level
		if kind == domain.ProductSubscription {
			p.Duration = ""
		}
		check(t, s.Catalog.CreateProduct(ctx, p))
		return p
	}
	underscore := mk("pro_card", "Pro 月卡", domain.ProductMembershipCard, 1)
	mk("proxcard", "Max 月卡", domain.ProductMembershipCard, 2)
	percent := mk("sub_100", "100% 订阅", domain.ProductSubscription, 1)
	mk("sub_50", "五十订阅", domain.ProductSubscription, 2)
	team := mk("team_card", "团队月卡", domain.ProductMembershipCard, 3)
	team.Status = domain.ProductDraft
	check(t, s.Catalog.UpdateProduct(ctx, team))
	pg, err := page.New(1, 10)
	check(t, err)
	codes := func(f domain.ProductFilter) []string {
		t.Helper()
		r, err := s.Catalog.ListProducts(ctx, f, page.Sort{Field: "code"}, pg)
		check(t, err)
		out := []string{}
		for _, p := range r.Items {
			out = append(out, p.Code)
		}
		if r.Total != len(out) {
			t.Fatalf("Total %d 与条数 %d 不一致", r.Total, len(out))
		}
		return out
	}
	for _, c := range []struct {
		name string
		f    domain.ProductFilter
		want []string
	}{
		{"名称不区分大小写", domain.ProductFilter{Keyword: "pRO 月"}, []string{underscore.Code}},
		{"编码不区分大小写", domain.ProductFilter{Keyword: "SUB"}, []string{"sub_100", "sub_50"}},
		{"_ 按字面匹配", domain.ProductFilter{Keyword: "o_c"}, []string{underscore.Code}},
		{"% 按字面匹配", domain.ProductFilter{Keyword: "0%"}, []string{percent.Code}},
		{"按类型过滤", domain.ProductFilter{Kind: []domain.ProductKind{domain.ProductSubscription}}, []string{"sub_100", "sub_50"}},
		{"关键字和类型同时生效", domain.ProductFilter{Keyword: "card", Kind: []domain.ProductKind{domain.ProductSubscription}}, []string{}},
	} {
		if got := codes(c.f); !slices.Equal(got, c.want) {
			t.Errorf("%s：%v, want %v", c.name, got, c.want)
		}
	}
}

func productContract(t *testing.T, s Stores) {
	ctx := t.Context()
	p := validProduct()
	check(t, s.Catalog.CreateProduct(ctx, p))
	if p.CreatedAt.IsZero() || p.UpdatedAt.IsZero() {
		t.Fatal("CreateProduct 回填 created_at、updated_at")
	}
	got, err := s.Catalog.GetProduct(ctx, p.ID)
	check(t, err)
	same(t, "商品", p, got)

	dup := validProduct()
	dup.Code = p.Code
	wantErr(t, s.Catalog.CreateProduct(ctx, dup), domain.ErrProductCodeTaken)
	_, err = s.Catalog.GetProduct(ctx, id())
	wantErr(t, err, domain.ErrProductNotFound)
	byCode, err := s.Catalog.ProductByCode(ctx, p.Code)
	check(t, err)
	same(t, "按编码读", p, byCode)
	_, err = s.Catalog.ProductByCode(ctx, "missing")
	wantErr(t, err, domain.ErrProductNotFound)

	got.Title, got.Level, got.Duration = "新名称", 3, "P3M"
	check(t, s.Catalog.UpdateProduct(ctx, got))
	if got.Version != 2 {
		t.Fatalf("修改后版本 = %d", got.Version)
	}
	again, err := s.Catalog.GetProduct(ctx, p.ID)
	check(t, err)
	if again.Title != "新名称" || again.Level != 3 || again.Duration != "P3M" || again.Version != 2 {
		t.Fatalf("修改后读回 = %+v", again)
	}
	stale := *again
	stale.Version = 1
	wantErr(t, s.Catalog.UpdateProduct(ctx, &stale), domain.ErrProductConflict)
	missing := validProduct()
	wantErr(t, s.Catalog.UpdateProduct(ctx, missing), domain.ErrProductNotFound)

	other := validProduct()
	other.Kind, other.Duration, other.Status, other.Code = domain.ProductSubscription, "", domain.ProductDraft, "a_first"
	check(t, s.Catalog.CreateProduct(ctx, other))
	byIDs, err := s.Catalog.ProductsByIDs(ctx, []string{p.ID, id(), other.ID})
	check(t, err)
	if len(byIDs) != 2 {
		t.Fatalf("不存在的 ID 不出现在结果中：%d", len(byIDs))
	}
	pg, err := page.New(1, 10)
	check(t, err)
	r, err := s.Catalog.ListProducts(ctx, domain.ProductFilter{Status: []domain.ProductStatus{domain.ProductDraft}}, page.Sort{Field: "code"}, pg)
	check(t, err)
	if r.Total != 1 || r.Items[0].ID != other.ID {
		t.Fatalf("按状态筛选：%+v", r)
	}
	r, err = s.Catalog.ListProducts(ctx, domain.ProductFilter{}, page.Sort{Field: "code"}, pg)
	check(t, err)
	if r.Total != 2 || r.Items[0].Code != "a_first" {
		t.Fatalf("按编码排序：%+v", r.Items)
	}
	r, err = s.Catalog.ListProducts(ctx, domain.ProductFilter{Keyword: "新名"}, page.Sort{Field: "created_at", Desc: true}, pg)
	check(t, err)
	if r.Total != 1 || r.Items[0].ID != p.ID {
		t.Fatalf("按名称搜索：%+v", r.Items)
	}
	all, err := s.Catalog.ProductsByStatus(ctx, []domain.ProductStatus{domain.ProductActive, domain.ProductDraft})
	check(t, err)
	if len(all) != 2 {
		t.Fatalf("按状态取全部商品：%+v", all)
	}
}

func validListing(productID string) *domain.Listing {
	start := base
	return &domain.Listing{
		ID: id(), ProductID: productID, Channel: "apple", ChannelApp: "app1",
		ExternalRef: map[string]string{"productId": "pro.monthly." + id()[24:]}, PriceSource: domain.PriceChannel, AmountCents: 6800,
		Audience: domain.Conditions{Platforms: []string{"ios"}, OS: []string{"ios"}, MinVersion: "1.2", MaxVersion: "9"},
		StartsAt: &start, EndsAt: ptr(base.Add(time.Hour)), Sort: 3, Status: domain.ListingActive, Version: 1,
	}
}

func listingContract(t *testing.T, s Stores) {
	ctx := t.Context()
	productID := id()
	l := validListing(productID)
	check(t, s.Catalog.CreateListing(ctx, l))
	got, err := s.Catalog.GetListing(ctx, l.ID)
	check(t, err)
	same(t, "上架项", l, got)
	_, err = s.Catalog.GetListing(ctx, id())
	wantErr(t, err, domain.ErrListingNotFound)

	dup := validListing(id())
	dup.ExternalRef = l.ExternalRef
	wantErr(t, s.Catalog.CreateListing(ctx, dup), domain.ErrListingTaken)
	dup.ChannelApp = "app2"
	check(t, s.Catalog.CreateListing(ctx, dup))

	// 我方定价的上架项没有渠道商品标识，同一渠道可以有多个。
	for i := range 2 {
		m := &domain.Listing{ID: id(), ProductID: productID, Channel: "wechatpay", PriceSource: domain.PriceMerchant,
			Status: domain.ListingDraft, Sort: i, AmountCents: 100, Version: 1}
		check(t, s.Catalog.CreateListing(ctx, m))
	}
	ls, err := s.Catalog.ListingsByProduct(ctx, productID)
	check(t, err)
	if len(ls) != 3 || ls[0].Sort != 0 || ls[0].AmountCents != 100 || ls[2].ID != l.ID {
		t.Fatalf("按 sort 排序：%+v", ls)
	}
	active, err := s.Catalog.ActiveListings(ctx)
	check(t, err)
	if len(active) != 2 {
		t.Fatalf("只返回 active 的上架项：%d", len(active))
	}
	many, err := s.Catalog.ListingsByProducts(ctx, []string{productID, dup.ProductID, id()})
	check(t, err)
	if len(many) != 4 {
		t.Fatalf("按多个商品取上架项：%+v", many)
	}
	none, err := s.Catalog.ListingsByProducts(ctx, nil)
	check(t, err)
	if len(none) != 0 {
		t.Fatalf("没有商品时为空：%+v", none)
	}
	byRef, err := s.Catalog.ListingByExternalRef(ctx, "apple", "app1", l.ExternalKey())
	check(t, err)
	if byRef.ID != l.ID {
		t.Fatalf("按渠道商品标识找上架项：%+v", byRef)
	}

	got.AmountCents = 899
	got.Status, got.StartsAt = domain.ListingArchived, nil
	check(t, s.Catalog.UpdateListing(ctx, got))
	again, err := s.Catalog.GetListing(ctx, l.ID)
	check(t, err)
	if again.Version != 2 || again.AmountCents != 899 || again.StartsAt != nil || again.Status != domain.ListingArchived {
		t.Fatalf("修改后读回：%+v", again)
	}
	stale := *again
	stale.Version = 1
	wantErr(t, s.Catalog.UpdateListing(ctx, &stale), domain.ErrListingConflict)
	stale.ID = id()
	wantErr(t, s.Catalog.UpdateListing(ctx, &stale), domain.ErrListingNotFound)
}
