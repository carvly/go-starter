package adminapi_test

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"app.local/internal/config"
	"app.local/internal/modules/billing/adminapi"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/tracing"
)

type harness struct {
	e     *echo.Echo
	svc   *domain.Service
	pay   *domaintest.Checkout
	pub   *domaintest.Publisher
	users *domaintest.Users
}

func newServer(t *testing.T) *harness {
	t.Helper()
	store := domaintest.NewStore()
	d := store.Deps()
	pay, pub := &domaintest.Checkout{ChannelName: "wechatpay"}, &domaintest.Publisher{}
	users := &domaintest.Users{Live: map[string]bool{}}
	d.Publisher, d.Users = pub, users
	d.Channels = domain.NewChannels([]domain.Channel{pay}, []string{"wechatpay"})
	d.Config = domain.Config{Location: time.UTC, OrderTTL: 30 * time.Minute, RedeemPlatforms: []string{"web"}}
	svc := domain.NewService(d)
	domaintest.Define(svc)
	pass := func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			httpserver.SetStaffSession(c, httpserver.StaffSession{StaffID: "01936f3c-2b3c-7d4e-8f5a-6b7c8d9e0f1a"})
			return next(c)
		}
	}
	e, err := httpserver.NewAdmin(httpserver.AdminDeps{
		Tracer: tracing.Disabled(), Logger: slog.New(slog.DiscardHandler),
		HTTP:   config.HTTPConfig{BodyLimitBytes: 1 << 20, RequestTimeout: 5 * time.Second, GlobalRateLimitPerSecond: 1000},
		Origin: "https://admin.example.com", Auth: []echo.MiddlewareFunc{pass},
		Routes: []func(*echo.Group){func(g *echo.Group) { adminapi.Register(g, adminapi.NewHandler(svc)) }},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &harness{e: e, svc: svc, pay: pay, pub: pub, users: users}
}

func (h *harness) do(t *testing.T, method, path, body string) (int, map[string]any) {
	t.Helper()
	return h.doHeaders(t, method, path, body)
}

func (h *harness) doHeaders(t *testing.T, method, path, body string, headers ...string) (int, map[string]any) {
	t.Helper()
	rec, out := h.doRaw(t, method, path, body, headers...)
	return rec.Code, out
}

func (h *harness) doRaw(t *testing.T, method, path, body string, headers ...string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.e.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestProductAndListingHTTP(t *testing.T) {
	h := newServer(t)
	create := `{"code":"pro","kind":"non_renewing","title":"Pro","description":"专业版","period":"P1M","status":"draft","grants":[{"type":"tier","group":"plan","level":2}]}`
	code, product := h.do(t, http.MethodPost, "/admin/v1/billing/products", create)
	if code != http.StatusOK || product["code"] != "pro" {
		t.Fatalf("新建商品 = %d %v", code, product)
	}
	id := product["id"].(string)
	if code, list := h.do(t, http.MethodGet, "/admin/v1/billing/products?q=pro&kind=non_renewing&status=draft&page=1&size=20", ""); code != http.StatusOK || list["total"] != float64(1) {
		t.Fatalf("商品列表 = %d %v", code, list)
	}
	listing := `{"channel":"wechatpay","price_source":"merchant","audience":{"platforms":["web"]},"sort":0,"status":"draft","prices":[{"currency":"CNY","amount_cents":5800}]}`
	if code, got := h.do(t, http.MethodPost, "/admin/v1/billing/products/"+id+"/listings", listing); code != http.StatusOK || got["product_id"] != id {
		t.Fatalf("新建上架项 = %d %v", code, got)
	}
	code, detail := h.do(t, http.MethodGet, "/admin/v1/billing/products/"+id, "")
	if code != http.StatusOK || detail["id"] != id || len(detail["listings"].([]any)) != 1 {
		t.Fatalf("商品详情 = %d %v", code, detail)
	}
	if code, got := h.do(t, http.MethodPost, "/admin/v1/billing/products", `{"code":"bad","kind":"non_renewing","title":"Bad","period":"P1M","status":"draft","grants":[{"type":"tier"}]}`); code != http.StatusBadRequest || got["code"] != "billing_product_invalid" {
		t.Errorf("嵌套字段由领域规则校验 = %d %v", code, got)
	}
}

func TestProductListListingSummaryHTTP(t *testing.T) {
	h := newServer(t)
	_, product := h.do(t, http.MethodPost, "/admin/v1/billing/products",
		`{"code":"pack","kind":"consumable","title":"加油包","status":"active","grants":[{"type":"quota","key":"credits","amount":100}]}`)
	id := product["id"].(string)
	counts := func() (any, any) {
		t.Helper()
		code, list := h.do(t, http.MethodGet, "/admin/v1/billing/products", "")
		if code != http.StatusOK {
			t.Fatalf("商品列表 = %d %v", code, list)
		}
		item := list["items"].([]any)[0].(map[string]any)
		return item["listing_count"], item["on_sale_count"]
	}
	if total, onSale := counts(); total != float64(0) || onSale != float64(0) {
		t.Fatalf("没有上架项 = %v %v", total, onSale)
	}
	add := func(body string) {
		t.Helper()
		if code, got := h.do(t, http.MethodPost, "/admin/v1/billing/products/"+id+"/listings", body); code != http.StatusOK {
			t.Fatalf("新建上架项 = %d %v", code, got)
		}
	}
	price := `"price_source":"merchant","audience":{"platforms":[]},"sort":0,"prices":[{"currency":"CNY","amount_cents":600}]`
	add(`{"channel":"wechatpay",` + price + `,"status":"draft"}`)
	add(`{"channel":"wechatpay",` + price + `,"status":"active","ends_at":"2020-01-01T00:00:00Z"}`)
	if total, onSale := counts(); total != float64(2) || onSale != float64(0) {
		t.Fatalf("草稿和已过下架时间的不算在售 = %v %v", total, onSale)
	}
	add(`{"channel":"wechatpay",` + price + `,"status":"active"}`)
	if total, onSale := counts(); total != float64(3) || onSale != float64(1) {
		t.Fatalf("已上架的算在售 = %v %v", total, onSale)
	}
}

func TestListBillingChannelsHTTP(t *testing.T) {
	h := newServer(t)
	code, got := h.do(t, http.MethodGet, "/admin/v1/billing/channels", "")
	items, _ := got["items"].([]any)
	if code != http.StatusOK || len(items) != 1 {
		t.Fatalf("渠道列表 = %d %v", code, got)
	}
	ch := items[0].(map[string]any)
	if ch["name"] != "wechatpay" || ch["enabled"] != true || ch["price_source"] != "merchant" || len(ch["currencies"].([]any)) != 2 ||
		len(ch["ref_keys"].([]any)) != 0 || len(ch["product_kinds"].([]any)) != 3 {
		t.Errorf("渠道 = %v", ch)
	}
}

func TestBillingDefinitionsHTTP(t *testing.T) {
	h := newServer(t)
	code, got := h.do(t, http.MethodGet, "/admin/v1/billing/definitions", "")
	if code != http.StatusOK {
		t.Fatalf("登记的名字 = %d %v", code, got)
	}
	features, groups, meters := got["features"].([]any), got["tier_groups"].([]any), got["meters"].([]any)
	if f := features[0].(map[string]any); f["name"] != "export_pdf" || f["title"] != "功能 export_pdf" || f["description"] != "" {
		t.Errorf("功能 = %v", f)
	}
	if g := groups[0].(map[string]any); g["name"] != "plan" || len(g["levels"].([]any)) != 4 ||
		g["levels"].([]any)[1].(map[string]any)["title"] != "专业版" {
		t.Errorf("档位组 = %v", g)
	}
	if m := meters[0].(map[string]any); m["name"] != "chat_tokens" || m["unit"] != "token" || m["quota"] != "credits" || m["tier_group"] != "plan" {
		t.Errorf("计量项 = %v", m)
	}
	if p := got["platforms"].([]any)[0].(map[string]any); p["name"] != "android" || p["title"] != "安卓 App" || len(got["os"].([]any)) != 3 {
		t.Errorf("端、系统 = %v %v", got["platforms"], got["os"])
	}
	if rules := got["eligibility_rules"].([]any); len(rules) != 0 {
		t.Errorf("没有登记资格规则 = %v", rules)
	}
}

func TestMeterHTTP(t *testing.T) {
	h := newServer(t)
	if code, got := h.do(t, http.MethodPost, "/admin/v1/billing/meters/tokens/rates", `{"credits":1,"per_units":1}`); code != http.StatusNotFound || got["code"] != "meter_not_found" {
		t.Fatalf("计量项没有登记 = %d %v", code, got)
	}
	path := "/admin/v1/billing/meters/chat_tokens"
	if code, got := h.do(t, http.MethodPost, path+"/rates", `{"credits":1,"per_units":1000,"effective_from":"2020-01-01T00:00:00Z"}`); code != http.StatusOK || got["meter_code"] != "chat_tokens" {
		t.Errorf("追加费率 = %d %v", code, got)
	}
	if code, got := h.do(t, http.MethodGet, path, ""); code != http.StatusOK || len(got["rates"].([]any)) != 1 {
		t.Errorf("计量项详情 = %d %v", code, got)
	}
	code, got := h.do(t, http.MethodGet, "/admin/v1/billing/meters", "")
	items, _ := got["items"].([]any)
	if code != http.StatusOK || len(items) != 2 {
		t.Fatalf("计量项列表 = %d %v", code, got)
	}
	if m := items[0].(map[string]any); m["code"] != "chat_tokens" || len(m["current_rates"].([]any)) != 1 || len(items[1].(map[string]any)["current_rates"].([]any)) != 0 {
		t.Errorf("现在生效的价格 = %v", items)
	}
}

func TestCapabilitiesAndProductOptionsHTTP(t *testing.T) {
	h := newServer(t)
	ctx := t.Context()
	p := &domain.Product{Code: "topup", Kind: domain.ProductConsumable, Title: "充值", Status: domain.ProductActive,
		Grants: []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 100, Kind: domain.BucketTopup}}}
	if err := h.svc.CreateProduct(ctx, p); err != nil {
		t.Fatal(err)
	}
	promo := &domain.Promotion{Name: "九折", ProductIDs: []string{p.ID}, Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 10}}
	if err := h.svc.CreatePromotion(ctx, promo); err != nil {
		t.Fatal(err)
	}
	code, got := h.do(t, http.MethodGet, "/admin/v1/billing/capabilities", "")
	credits, _ := got["quotas"].(map[string]any)["credits"].([]any)
	if code != http.StatusOK || len(credits) != 3 {
		t.Fatalf("业务能力 = %d %v", code, got)
	}
	if r := credits[0].(map[string]any); r["kind"] != "product" || r["id"] != p.ID || r["title"] != "充值" || r["relation"] != "grant" {
		t.Errorf("商品发放额度 = %v", r)
	}
	if _, ok := got["features"].(map[string]any); !ok {
		t.Errorf("没有引用的类别也是对象：%v", got)
	}

	code, got = h.do(t, http.MethodGet, "/admin/v1/billing/product-options?q=充值", "")
	if items, _ := got["items"].([]any); code != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["code"] != "topup" {
		t.Fatalf("搜商品 = %d %v", code, got)
	}
	code, got = h.do(t, http.MethodGet, "/admin/v1/billing/product-options?ids="+p.ID+",bad", "")
	if code != http.StatusBadRequest || got["code"] != "billing_product_ids_invalid" {
		t.Fatalf("非法 ID = %d %v", code, got)
	}
	code, got = h.do(t, http.MethodGet, "/admin/v1/billing/promotions?product_id="+p.ID, "")
	if code != http.StatusOK || got["total"] != float64(1) {
		t.Fatalf("按商品筛优惠 = %d %v", code, got)
	}
	code, got = h.do(t, http.MethodGet, "/admin/v1/billing/redeem-batches?product_id="+p.ID, "")
	if code != http.StatusOK || got["total"] != float64(0) {
		t.Fatalf("按商品筛兑换码批次 = %d %v", code, got)
	}
}

// 免费试用的后台接口：新建时档位组由内容商品推出；同组再启用一份返回 trial_group_taken；乐观锁冲突返回 trial_conflict；
// 列表带领取人数。商品选项能按档位组和类型筛出能做试用内容的商品。
func TestTrialAdminHTTP(t *testing.T) {
	h := newServer(t)
	ctx := t.Context()
	card := &domain.Product{Code: "plan_pro_card", Kind: domain.ProductNonRenewing, Title: "Pro 月卡", Period: "P1M", Status: domain.ProductArchived,
		Grants: []domain.Grant{{Type: domain.GrantTier, Group: "plan", Level: 2}}}
	topup := &domain.Product{Code: "topup", Kind: domain.ProductConsumable, Title: "充值", Status: domain.ProductActive,
		Grants: []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 100, Kind: domain.BucketTopup}}}
	for _, p := range []*domain.Product{card, topup} {
		if err := h.svc.CreateProduct(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	code, got := h.do(t, http.MethodGet, "/admin/v1/billing/product-options?tier_group=plan&kind=subscription,non_renewing&status=active,archived", "")
	if items, _ := got["items"].([]any); code != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["id"] != card.ID {
		t.Fatalf("按档位组筛商品 = %d %v", code, got)
	}

	body := `{"product_id":"` + card.ID + `","duration":"P3D","conditions":{"rules":[]},"status":"active"}`
	code, created := h.do(t, http.MethodPost, "/admin/v1/billing/trials", body)
	if code != http.StatusOK || created["tier_group"] != "plan" || created["version"] != float64(1) || created["claimed_count"] != float64(0) ||
		created["level"] != float64(2) {
		t.Fatalf("新建 = %d %v", code, created)
	}
	id := created["id"].(string)
	if code, got := h.do(t, http.MethodPost, "/admin/v1/billing/trials", body); code != http.StatusConflict || got["code"] != "trial_group_taken" {
		t.Fatalf("同组第二份启用 = %d %v", code, got)
	}
	topupBody := `{"product_id":"` + topup.ID + `","duration":"P3D","conditions":{"rules":[]},"status":"inactive"}`
	if code, got := h.do(t, http.MethodPost, "/admin/v1/billing/trials", topupBody); code != http.StatusBadRequest || got["code"] != "billing_trial_invalid" {
		t.Fatalf("内容不是订阅或月卡 = %d %v", code, got)
	}

	user := "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f"
	if _, err := h.svc.StartTrial(ctx, user, "plan", domain.ClientContext{Platform: "web"}); err != nil {
		t.Fatal(err)
	}
	code, got = h.do(t, http.MethodGet, "/admin/v1/billing/trials", "")
	if items, _ := got["items"].([]any); code != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["claimed_count"] != float64(1) {
		t.Fatalf("列表带领取人数 = %d %v", code, got)
	}
	update := `{"product_id":"` + card.ID + `","duration":"P1D","conditions":{"rules":[]},"status":"inactive","version":1}`
	if code, got := h.do(t, http.MethodPatch, "/admin/v1/billing/trials/"+id, update); code != http.StatusOK || got["version"] != float64(2) ||
		got["status"] != "inactive" || got["claimed_count"] != float64(1) {
		t.Fatalf("编辑 = %d %v", code, got)
	}
	if code, got := h.do(t, http.MethodPatch, "/admin/v1/billing/trials/"+id, update); code != http.StatusConflict || got["code"] != "trial_conflict" {
		t.Fatalf("基于旧版本保存 = %d %v", code, got)
	}
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/trials/"+id, ""); code != http.StatusOK || got["duration"] != "P1D" {
		t.Fatalf("详情 = %d %v", code, got)
	}
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/trials/01936f3e-0000-7c4d-9e5f-0a1b2c3d4e5f", ""); code != http.StatusNotFound {
		t.Fatalf("不存在 = %d %v", code, got)
	}
}

// 试用不能删除，停用的会一直留着：历史试用超过 100 份（都引用同一个商品）时列表照常返回，每项带级别和内容商品。
func TestTrialAdminHTTP_ManyHistoricalTrials(t *testing.T) {
	h := newServer(t)
	ctx := t.Context()
	card := &domain.Product{Code: "plan_pro_card", Kind: domain.ProductNonRenewing, Title: "Pro 月卡", Period: "P1M", Status: domain.ProductArchived,
		Grants: []domain.Grant{{Type: domain.GrantTier, Group: "plan", Level: 2}}}
	if err := h.svc.CreateProduct(ctx, card); err != nil {
		t.Fatal(err)
	}
	for i := range 101 {
		status := domain.TrialInactive
		if i == 0 {
			status = domain.TrialActive
		}
		if err := h.svc.CreateTrial(ctx, &domain.Trial{ProductID: card.ID, Duration: "P3D", Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	code, got := h.do(t, http.MethodGet, "/admin/v1/billing/trials", "")
	items, _ := got["items"].([]any)
	if code != http.StatusOK || len(items) != 101 {
		t.Fatalf("列表 = %d %v", code, got["code"])
	}
	last := items[100].(map[string]any)
	if last["level"] != float64(2) || last["product_title"] != "Pro 月卡" || last["product_status"] != "archived" {
		t.Fatalf("每项带内容商品的级别、名称和状态：%v", last)
	}
}

func TestOrderRefundAdminHTTP(t *testing.T) {
	h := newServer(t)
	ctx := t.Context()
	p := &domain.Product{Code: "topup", Kind: domain.ProductConsumable, Title: "充值", Status: domain.ProductActive,
		Grants: []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 100, Kind: domain.BucketTopup}}}
	if err := h.svc.CreateProduct(ctx, p); err != nil {
		t.Fatal(err)
	}
	l := &domain.Listing{ProductID: p.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		Prices: []domain.Price{{Currency: "CNY", AmountCents: 100}}}
	if err := h.svc.CreateListing(ctx, l); err != nil {
		t.Fatal(err)
	}
	o, err := h.svc.CreateOrder(ctx, "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f", domain.CreateOrderInput{ListingID: l.ID, Quantity: 1, IdempotencyKey: "order-key"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ConfirmPayment(ctx, "wechatpay", o.ID, domain.PaymentResult{ChannelTxnID: "txn-admin", AmountCents: 100, Currency: "CNY", PaidAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/orders?order_number="+o.Number(), ""); code != http.StatusOK || got["total"] != float64(1) {
		t.Fatalf("后台订单列表 = %d %v", code, got)
	}
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/orders/"+o.ID, ""); code != http.StatusOK || got["order"].(map[string]any)["id"] != o.ID || len(got["buckets"].([]any)) != 1 {
		t.Fatalf("后台订单详情 = %d %v", code, got)
	}
	body := `{"amount_cents":40,"reason":"用户申请","note":"内部核对"}`
	code, refund := h.doHeaders(t, http.MethodPost, "/admin/v1/billing/orders/"+o.ID+"/refunds", body, "Idempotency-Key", "refund-key")
	if code != http.StatusOK || refund["reason"] != "用户申请" || refund["note"] != "内部核对" || len(h.pub.Refunds) != 1 {
		t.Fatalf("发起退款 = %d %v", code, refund)
	}
	if code, again := h.doHeaders(t, http.MethodPost, "/admin/v1/billing/orders/"+o.ID+"/refunds", body, "Idempotency-Key", "refund-key"); code != http.StatusOK || again["id"] != refund["id"] {
		t.Fatalf("重放 = %d %v", code, again)
	}
	if code, got := h.doHeaders(t, http.MethodPost, "/admin/v1/billing/orders/"+o.ID+"/refunds", `{"amount_cents":40,"reason":"用户申请","note":"变了"}`, "Idempotency-Key", "refund-key"); code != http.StatusConflict || got["code"] != "idempotency_key_reused" {
		t.Fatalf("同 Key 换内容 = %d %v", code, got)
	}
	if err := h.svc.ProcessRefund(ctx, refund["id"].(string)); err != nil {
		t.Fatal(err)
	}
	if len(h.pay.RefundRequests) != 1 || h.pay.RefundRequests[0].Reason != "用户申请" {
		t.Fatalf("渠道请求只带用户可见原因：%+v", h.pay.RefundRequests)
	}
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/refunds/"+refund["id"].(string), ""); code != http.StatusOK || len(got["reclaim_logs"].([]any)) != 1 {
		t.Fatalf("退款详情和收回记录 = %d %v", code, got)
	}
	if code, _ := h.do(t, http.MethodPost, "/admin/v1/billing/orders/"+o.ID+"/sync", ""); code != http.StatusAccepted {
		t.Fatalf("同步订单 = %d", code)
	}
	if code, _ := h.do(t, http.MethodPost, "/admin/v1/billing/refunds/"+refund["id"].(string)+"/sync", ""); code != http.StatusAccepted {
		t.Fatalf("已有最终结果的退款同步幂等 = %d", code)
	}
}

func TestUserAwardAndBucketAdminHTTP(t *testing.T) {
	h := newServer(t)
	user := "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f"
	h.users.Live[user] = true
	p := &domain.Product{Code: "grant_topup", Kind: domain.ProductConsumable, Title: "补偿额度", Status: domain.ProductActive,
		Grants: []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 100}, {Type: domain.GrantFeature, Key: "premium"}}}
	if err := h.svc.CreateProduct(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	body := `{"user_id":"` + user + `","product_id":"` + p.ID + `","source":"admin","reason":"故障补偿"}`
	code, award := h.doHeaders(t, http.MethodPost, "/admin/v1/billing/awards", body, "Idempotency-Key", "grant-http")
	if code != http.StatusOK || award["user_id"] != user {
		t.Fatalf("授予 = %d %v", code, award)
	}
	if code, again := h.doHeaders(t, http.MethodPost, "/admin/v1/billing/awards", body, "Idempotency-Key", "grant-http"); code != http.StatusOK || again["id"] != award["id"] {
		t.Fatalf("授予重放 = %d %v", code, again)
	}
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/users/"+user+"/quota", ""); code != http.StatusOK || len(got["balances"].([]any)) != 1 {
		t.Fatalf("用户额度 = %d %v", code, got)
	}
	code, buckets := h.do(t, http.MethodGet, "/admin/v1/billing/users/"+user+"/buckets", "")
	if code != http.StatusOK || len(buckets["items"].([]any)) != 1 {
		t.Fatalf("用户桶 = %d %v", code, buckets)
	}
	bucketID := buckets["items"].([]any)[0].(map[string]any)["id"].(string)
	if code, got := h.do(t, http.MethodPost, "/admin/v1/billing/buckets/"+bucketID+"/revoke", `{"reason":"误发"}`); code != http.StatusOK || got["revoke_reason"] != "误发" {
		t.Fatalf("回收桶 = %d %v", code, got)
	}
	if code, got := h.do(t, http.MethodPost, "/admin/v1/billing/awards/"+award["id"].(string)+"/revoke", `{"reason":"活动结束"}`); code != http.StatusNoContent || len(got) != 0 {
		t.Fatalf("收回授予 = %d %v", code, got)
	}
	code, entitlements := h.do(t, http.MethodGet, "/admin/v1/billing/users/"+user+"/entitlements", "")
	if code != http.StatusOK || len(entitlements["reclaim_logs"].([]any)) != 2 {
		t.Fatalf("用户收回记录 = %d %v", code, entitlements)
	}
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/users/"+user+"/awards", ""); code != http.StatusOK || got["total"] != float64(1) {
		t.Fatalf("授予记录 = %d %v", code, got)
	}
}

func TestPromotionHTTP(t *testing.T) {
	h := newServer(t)
	p := &domain.Product{Code: "promotion_http", Kind: domain.ProductConsumable, Title: "充值", Status: domain.ProductActive,
		Grants: []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 100, Kind: domain.BucketTopup}}}
	if err := h.svc.CreateProduct(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	body := `{"name":"新客优惠","code":"WELCOME","product_ids":["` + p.ID + `"],"discount":{"type":"amount","amounts":[{"currency":"cny","amount_cents":1000}]},"conditions":{"min_tier":{"group":"plan","min_tier_level":1},"platforms":["web"],"min_version":"2.0.0","rules":[]},"total_limit":10,"once_per_user":true,"status":"disabled"}`
	code, created := h.do(t, http.MethodPost, "/admin/v1/billing/promotions", body)
	if code != http.StatusOK || created["status"] != "disabled" || created["discount"].(map[string]any)["amounts"].([]any)[0].(map[string]any)["currency"] != "CNY" {
		t.Fatalf("新建优惠默认停用并转换币种金额 = %d %v", code, created)
	}
	id := created["id"].(string)
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/promotions?status=disabled&has_code=true", ""); code != http.StatusOK || got["total"] != float64(1) {
		t.Fatalf("优惠筛选 = %d %v", code, got)
	}
	update := strings.Replace(strings.TrimSuffix(body, "}"), `"status":"disabled"`, `"status":"active","version":1`, 1) + "}"
	if code, got := h.do(t, http.MethodPatch, "/admin/v1/billing/promotions/"+id, update); code != http.StatusOK || got["version"] != float64(2) {
		t.Fatalf("编辑优惠 = %d %v", code, got)
	}
	if code, got := h.do(t, http.MethodPatch, "/admin/v1/billing/promotions/"+id, update); code != http.StatusConflict || got["code"] != "promotion_conflict" {
		t.Fatalf("优惠乐观锁 = %d %v", code, got)
	}
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/promotions/"+id, ""); code != http.StatusOK || got["conditions"].(map[string]any)["min_tier"] == nil || got["conditions"].(map[string]any)["min_version"] != "2.0.0" {
		t.Fatalf("优惠详情保留可选对象 = %d %v", code, got)
	}
}

func TestRedeemBatchHTTP(t *testing.T) {
	h := newServer(t)
	p := &domain.Product{Code: "redeem_http", Kind: domain.ProductConsumable, Title: "充值", Status: domain.ProductActive,
		Grants: []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 100, Kind: domain.BucketTopup}}}
	if err := h.svc.CreateProduct(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	body := `{"name":"活动码","purpose":"campaign","product_id":"` + p.ID + `","code_count":2,"once_per_user":false,"settle_price_cents":100,"settle_currency":"cny"}`
	first, created := h.doRaw(t, http.MethodPost, "/admin/v1/billing/redeem-batches", body, "Idempotency-Key", "redeem-http")
	codes := created["codes"].([]any)
	if first.Code != http.StatusOK || first.Header().Get("Cache-Control") != "no-store" || len(codes) != 2 || created["codes_unavailable"] != false {
		t.Fatalf("首次创建只交付一次明文 = %d %v", first.Code, created)
	}
	id := created["batch"].(map[string]any)["id"].(string)
	replay, repeated := h.doRaw(t, http.MethodPost, "/admin/v1/billing/redeem-batches", body, "Idempotency-Key", "redeem-http")
	if replay.Code != http.StatusOK || replay.Header().Get("Cache-Control") != "no-store" || repeated["codes_unavailable"] != true || repeated["codes"] != nil || strings.Contains(replay.Body.String(), codes[0].(string)) {
		t.Fatalf("重放不再返回明文 = %d %s", replay.Code, replay.Body.String())
	}
	if code, got := h.doRaw(t, http.MethodPost, "/admin/v1/billing/redeem-batches", strings.Replace(body, `"code_count":2`, `"code_count":1`, 1), "Idempotency-Key", "redeem-http"); code.Code != http.StatusConflict || got["code"] != "idempotency_key_reused" {
		t.Fatalf("批次同 Key 换内容 = %d %v", code.Code, got)
	}

	user := "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f"
	if _, err := h.svc.Redeem(t.Context(), user, codes[0].(string), domain.ClientContext{Platform: "web"}); err != nil {
		t.Fatal(err)
	}
	lookup, found := h.doRaw(t, http.MethodPost, "/admin/v1/billing/redeem-codes/lookup", `{"code":`+strconv.Quote(codes[0].(string))+`}`)
	hash := found["hash"].(string)
	if lookup.Code != http.StatusOK || lookup.Header().Get("Cache-Control") != "no-store" || len(hash) != 64 || found["status"] != "redeemed" || strings.Contains(lookup.Body.String(), codes[0].(string)) {
		t.Fatalf("查码只返回哈希和状态 = %d %s", lookup.Code, lookup.Body.String())
	}
	if code, got := h.doRaw(t, http.MethodPost, "/admin/v1/billing/redeem-codes/"+hash+"/void", `{"revoke":false,"reason":"泄露"}`); code.Code != http.StatusNoContent || strings.Contains(code.Body.String(), codes[0].(string)) || got != nil {
		t.Fatalf("按哈希作废 = %d %s", code.Code, code.Body.String())
	}

	if available, err := h.svc.Available(t.Context(), user, "credits"); err != nil || available != 100 {
		t.Fatalf("兑换已发放：%d %v", available, err)
	}
	if code, _ := h.do(t, http.MethodPost, "/admin/v1/billing/redeem-batches/"+id+"/void", `{"revoke":true,"reason":"渠道违约"}`); code != http.StatusAccepted {
		t.Fatalf("作废批次只受理任务 = %d", code)
	}
	if len(h.pub.AwardRevokes) != 1 {
		t.Fatalf("每个已兑换授予各有一个任务：%+v", h.pub.AwardRevokes)
	}
	if available, _ := h.svc.Available(t.Context(), user, "credits"); available != 100 {
		t.Fatalf("HTTP 请求不同步收回：%d", available)
	}
	task := h.pub.AwardRevokes[0]
	if err := h.svc.RevokeAwardFromBatch(t.Context(), task.AwardID, task.BatchID, task.StaffID, task.Reason); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.RevokeAwardFromBatch(t.Context(), task.AwardID, task.BatchID, task.StaffID, task.Reason); err != nil {
		t.Fatal(err)
	}
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/redeem-batches/"+id, ""); code != http.StatusOK || got["stats"].(map[string]any)["redeemed"] != float64(1) || got["stats"].(map[string]any)["revoked"] != float64(1) {
		t.Fatalf("批次收回进度 = %d %v", code, got)
	}
	if available, _ := h.svc.Available(t.Context(), user, "credits"); available != 0 {
		t.Fatalf("任务完成后收回：%d", available)
	}
}
