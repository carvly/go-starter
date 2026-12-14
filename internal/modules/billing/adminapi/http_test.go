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
	d.Config = domain.Config{Location: time.UTC, OrderTTL: 30 * time.Minute, RedeemPlatforms: []string{"web"}, Currency: "CNY"}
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
	create := `{"code":"pro","kind":"membership_card","title":"Pro","description":"专业版","level":2,"duration":"P1M","status":"draft"}`
	code, product := h.do(t, http.MethodPost, "/admin/v1/billing/products", create)
	if code != http.StatusOK || product["code"] != "pro" || product["level"] != float64(2) || product["duration"] != "P1M" {
		t.Fatalf("新建商品 = %d %v", code, product)
	}
	id := product["id"].(string)
	if code, list := h.do(t, http.MethodGet, "/admin/v1/billing/products?q=pro&kind=membership_card&status=draft&page=1&size=20", ""); code != http.StatusOK || list["total"] != float64(1) {
		t.Fatalf("商品列表 = %d %v", code, list)
	}
	listing := `{"channel":"wechatpay","price_source":"merchant","amount_cents":5800,"audience":{"platforms":["web"]},"sort":0,"status":"draft"}`
	if code, got := h.do(t, http.MethodPost, "/admin/v1/billing/products/"+id+"/listings", listing); code != http.StatusOK || got["product_id"] != id || got["amount_cents"] != float64(5800) {
		t.Fatalf("新建上架项 = %d %v", code, got)
	}
	code, detail := h.do(t, http.MethodGet, "/admin/v1/billing/products/"+id, "")
	if code != http.StatusOK || detail["id"] != id || detail["level"] != float64(2) || len(detail["listings"].([]any)) != 1 {
		t.Fatalf("商品详情 = %d %v", code, detail)
	}
	if code, got := h.do(t, http.MethodPost, "/admin/v1/billing/products", `{"code":"bad","kind":"membership_card","title":"Bad","level":1,"duration":"一个月","status":"draft"}`); code != http.StatusBadRequest || got["code"] != "billing_product_invalid" {
		t.Errorf("时长由领域规则校验 = %d %v", code, got)
	}
	if code, got := h.do(t, http.MethodPost, "/admin/v1/billing/products/"+id+"/listings", `{"channel":"wechatpay","price_source":"merchant","audience":{"platforms":["web"]},"sort":0,"status":"draft"}`); code != http.StatusBadRequest || got["code"] != "billing_listing_invalid" {
		t.Errorf("我方定价要填价格 = %d %v", code, got)
	}
}

func TestProductListListingSummaryHTTP(t *testing.T) {
	h := newServer(t)
	_, product := h.do(t, http.MethodPost, "/admin/v1/billing/products",
		`{"code":"pro_month","kind":"membership_card","title":"专业版会员卡","level":1,"duration":"P1M","status":"active"}`)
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
	price := `"price_source":"merchant","audience":{"platforms":[]},"sort":0,"amount_cents":600`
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
	if code != http.StatusOK || len(items) != 1 || got["currency"] != "CNY" {
		t.Fatalf("渠道列表 = %d %v", code, got)
	}
	ch := items[0].(map[string]any)
	if ch["name"] != "wechatpay" || ch["enabled"] != true || ch["price_source"] != "merchant" || ch["currencies"] != nil ||
		len(ch["ref_keys"].([]any)) != 0 || len(ch["product_kinds"].([]any)) != 1 || ch["product_kinds"].([]any)[0] != "membership_card" {
		t.Errorf("渠道 = %v", ch)
	}
}

func TestBillingDefinitionsHTTP(t *testing.T) {
	h := newServer(t)
	code, got := h.do(t, http.MethodGet, "/admin/v1/billing/definitions", "")
	if code != http.StatusOK {
		t.Fatalf("登记的名字 = %d %v", code, got)
	}
	levels := got["levels"].([]any)
	if len(levels) != 3 || levels[1].(map[string]any)["level"] != float64(2) || levels[1].(map[string]any)["title"] != "旗舰版" {
		t.Errorf("会员级别 = %v", levels)
	}
	for _, removed := range []string{"features", "quotas", "tier_groups", "meters"} {
		if _, ok := got[removed]; ok {
			t.Errorf("不再返回 %s：%v", removed, got)
		}
	}
	if p := got["platforms"].([]any)[0].(map[string]any); p["name"] != "android" || p["title"] != "安卓 App" || len(got["os"].([]any)) != 7 {
		t.Errorf("端、系统 = %v %v", got["platforms"], got["os"])
	}
	if rules := got["eligibility_rules"].([]any); len(rules) != 0 {
		t.Errorf("没有登记资格规则 = %v", rules)
	}
}

func TestCapabilitiesAndProductOptionsHTTP(t *testing.T) {
	h := newServer(t)
	ctx := t.Context()
	p := &domain.Product{Code: "max_month", Kind: domain.ProductMembershipCard, Title: "旗舰版会员卡", Level: 2, Duration: "P1M", Status: domain.ProductActive}
	if err := h.svc.CreateProduct(ctx, p); err != nil {
		t.Fatal(err)
	}
	promo := &domain.Promotion{Name: "会员九折", ProductIDs: []string{p.ID}, Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 10},
		Conditions: domain.Conditions{MinLevel: 2}}
	if err := h.svc.CreatePromotion(ctx, promo); err != nil {
		t.Fatal(err)
	}
	code, got := h.do(t, http.MethodGet, "/admin/v1/billing/capabilities", "")
	refs, _ := got["levels"].(map[string]any)["2"].([]any)
	if code != http.StatusOK || len(refs) != 2 {
		t.Fatalf("业务能力 = %d %v", code, got)
	}
	if r := refs[0].(map[string]any); r["kind"] != "product" || r["id"] != p.ID || r["title"] != "旗舰版会员卡" || r["relation"] != "sells" {
		t.Errorf("商品卖这一级 = %v", r)
	}
	if r := refs[1].(map[string]any); r["kind"] != "promotion" || r["relation"] != "min_level" {
		t.Errorf("优惠的会员专享价 = %v", r)
	}
	if _, ok := got["eligibility_rules"].(map[string]any); !ok {
		t.Errorf("没有引用的类别也是对象：%v", got)
	}

	code, got = h.do(t, http.MethodGet, "/admin/v1/billing/product-options?q=旗舰", "")
	if items, _ := got["items"].([]any); code != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["code"] != "max_month" ||
		items[0].(map[string]any)["level"] != float64(2) {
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
}

// 免费试用是全项目一份设置：从没保存过时是未启用、版本 0；保存带乐观锁；返回领取人数。
func TestTrialAdminHTTP(t *testing.T) {
	h := newServer(t)
	ctx := t.Context()
	code, got := h.do(t, http.MethodGet, "/admin/v1/billing/trial", "")
	if code != http.StatusOK || got["enabled"] != false || got["version"] != float64(0) || got["claimed_count"] != float64(0) {
		t.Fatalf("没保存过 = %d %v", code, got)
	}
	body := `{"enabled":true,"level":1,"duration":"P3D","conditions":{"rules":[]},"version":0}`
	code, saved := h.do(t, http.MethodPut, "/admin/v1/billing/trial", body)
	if code != http.StatusOK || saved["version"] != float64(1) || saved["level"] != float64(1) || saved["updated_at"] == nil {
		t.Fatalf("保存 = %d %v", code, saved)
	}
	if code, got := h.do(t, http.MethodPut, "/admin/v1/billing/trial", body); code != http.StatusConflict || got["code"] != "trial_conflict" {
		t.Fatalf("基于旧版本保存 = %d %v", code, got)
	}
	if code, got := h.do(t, http.MethodPut, "/admin/v1/billing/trial", `{"enabled":true,"level":1,"duration":"P20Y","conditions":{"rules":[]},"version":1}`); code != http.StatusBadRequest || got["code"] != "billing_trial_invalid" {
		t.Fatalf("时长超过上限 = %d %v", code, got)
	}

	user := "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f"
	if _, err := h.svc.StartTrial(ctx, user, domain.ClientContext{Platform: "web"}); err != nil {
		t.Fatal(err)
	}
	update := `{"enabled":false,"level":2,"duration":"P1D","conditions":{"rules":[]},"version":1}`
	if code, got := h.do(t, http.MethodPut, "/admin/v1/billing/trial", update); code != http.StatusOK || got["version"] != float64(2) ||
		got["enabled"] != false || got["claimed_count"] != float64(1) {
		t.Fatalf("停用 = %d %v", code, got)
	}
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/trial", ""); code != http.StatusOK || got["duration"] != "P1D" || got["claimed_count"] != float64(1) {
		t.Fatalf("读设置 = %d %v", code, got)
	}
}

func TestOrderRefundAdminHTTP(t *testing.T) {
	h := newServer(t)
	ctx := t.Context()
	p := &domain.Product{Code: "pro_month", Kind: domain.ProductMembershipCard, Title: "专业版会员卡", Level: 1, Duration: "P1M", Status: domain.ProductActive}
	if err := h.svc.CreateProduct(ctx, p); err != nil {
		t.Fatal(err)
	}
	l := &domain.Listing{ProductID: p.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive, AmountCents: 100}
	if err := h.svc.CreateListing(ctx, l); err != nil {
		t.Fatal(err)
	}
	o, err := h.svc.CreateOrder(ctx, "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f", domain.CreateOrderInput{ListingID: l.ID, Quantity: 1, IdempotencyKey: "order-key",
		Client: domain.ClientContext{Platform: "web", OS: "macos"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ConfirmPayment(ctx, "wechatpay", o.ID, domain.PaymentResult{ChannelTxnID: "txn-admin", AmountCents: 100, Currency: "CNY", PaidAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/orders?order_number="+o.Number(), ""); code != http.StatusOK || got["total"] != float64(1) {
		t.Fatalf("后台订单列表 = %d %v", code, got)
	}
	code, detail := h.do(t, http.MethodGet, "/admin/v1/billing/orders/"+o.ID, "")
	if term, _ := detail["term"].(map[string]any); code != http.StatusOK || detail["order"].(map[string]any)["id"] != o.ID || term["level"] != float64(1) ||
		len(detail["segments"].([]any)) != 1 || len(detail["changes"].([]any)) != 1 {
		t.Fatalf("后台订单详情 = %d %v", code, detail)
	}
	body := `{"amount_cents":100,"reason":"用户申请","note":"内部核对"}`
	code, refund := h.doHeaders(t, http.MethodPost, "/admin/v1/billing/orders/"+o.ID+"/refunds", body, "Idempotency-Key", "refund-key")
	if code != http.StatusOK || refund["reason"] != "用户申请" || refund["note"] != "内部核对" || len(h.pub.Refunds) != 1 {
		t.Fatalf("发起退款 = %d %v", code, refund)
	}
	if code, again := h.doHeaders(t, http.MethodPost, "/admin/v1/billing/orders/"+o.ID+"/refunds", body, "Idempotency-Key", "refund-key"); code != http.StatusOK || again["id"] != refund["id"] {
		t.Fatalf("重放 = %d %v", code, again)
	}
	if code, got := h.doHeaders(t, http.MethodPost, "/admin/v1/billing/orders/"+o.ID+"/refunds", `{"amount_cents":100,"reason":"用户申请","note":"变了"}`, "Idempotency-Key", "refund-key"); code != http.StatusConflict || got["code"] != "idempotency_key_reused" {
		t.Fatalf("同 Key 换内容 = %d %v", code, got)
	}
	if err := h.svc.ProcessRefund(ctx, refund["id"].(string)); err != nil {
		t.Fatal(err)
	}
	if len(h.pay.RefundRequests) != 1 || h.pay.RefundRequests[0].Reason != "用户申请" {
		t.Fatalf("渠道请求只带用户可见原因：%+v", h.pay.RefundRequests)
	}
	code, got := h.do(t, http.MethodGet, "/admin/v1/billing/refunds/"+refund["id"].(string), "")
	changes, _ := got["changes"].([]any)
	if code != http.StatusOK || len(changes) != 1 || changes[0].(map[string]any)["kind"] != "revoked" || changes[0].(map[string]any)["cause"] != "refund" {
		t.Fatalf("全额退款收回时长，退款详情带变动记录 = %d %v", code, got)
	}
	if code, _ := h.do(t, http.MethodPost, "/admin/v1/billing/orders/"+o.ID+"/sync", ""); code != http.StatusAccepted {
		t.Fatalf("同步订单 = %d", code)
	}
	if code, _ := h.do(t, http.MethodPost, "/admin/v1/billing/refunds/"+refund["id"].(string)+"/sync", ""); code != http.StatusAccepted {
		t.Fatalf("已有最终结果的退款同步幂等 = %d", code)
	}
}

func TestUserAwardAndMembershipAdminHTTP(t *testing.T) {
	h := newServer(t)
	user := "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f"
	h.users.Live[user] = true
	body := `{"user_id":"` + user + `","level":2,"duration":"P7D","source":"admin","reason":"故障补偿"}`
	code, award := h.doHeaders(t, http.MethodPost, "/admin/v1/billing/awards", body, "Idempotency-Key", "grant-http")
	if code != http.StatusOK || award["user_id"] != user || award["level"] != float64(2) || award["duration"] != "P7D" {
		t.Fatalf("授予 = %d %v", code, award)
	}
	if code, again := h.doHeaders(t, http.MethodPost, "/admin/v1/billing/awards", body, "Idempotency-Key", "grant-http"); code != http.StatusOK || again["id"] != award["id"] {
		t.Fatalf("授予重放 = %d %v", code, again)
	}
	if code, got := h.doHeaders(t, http.MethodPost, "/admin/v1/billing/awards", `{"user_id":"`+user+`","level":1,"duration":"P20Y","source":"admin","reason":"填错"}`, "Idempotency-Key", "grant-bad"); code != http.StatusBadRequest || got["code"] != "billing_award_invalid" {
		t.Fatalf("时长超过上限 = %d %v", code, got)
	}
	code, got := h.do(t, http.MethodGet, "/admin/v1/billing/users/"+user+"/membership", "")
	if code != http.StatusOK || got["level"] != float64(2) || len(got["current"].([]any)) != 1 {
		t.Fatalf("用户会员 = %d %v", code, got)
	}
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/users/"+user+"/membership-segments", ""); code != http.StatusOK ||
		got["total"] != float64(1) || len(got["items"].([]any)) != 1 {
		t.Fatalf("用户的时段分页 = %d %v", code, got)
	}
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/users/"+user+"/membership-changes", ""); code != http.StatusOK || got["total"] != float64(1) {
		t.Fatalf("用户的变动记录分页 = %d %v", code, got)
	}
	if code, got := h.do(t, http.MethodPost, "/admin/v1/billing/awards/"+award["id"].(string)+"/revoke", `{"reason":"活动结束"}`); code != http.StatusNoContent || len(got) != 0 {
		t.Fatalf("收回授予 = %d %v", code, got)
	}
	if code, got = h.do(t, http.MethodGet, "/admin/v1/billing/users/"+user+"/membership", ""); code != http.StatusOK || got["level"] != float64(0) {
		t.Fatalf("收回后的会员 = %d %v", code, got)
	}
	code, got = h.do(t, http.MethodGet, "/admin/v1/billing/users/"+user+"/membership-changes?page=1&size=1", "")
	if code != http.StatusOK || got["total"] != float64(2) || len(got["items"].([]any)) != 1 || got["items"].([]any)[0].(map[string]any)["kind"] != "revoked" {
		t.Fatalf("收回后的变动记录，时间倒序分页 = %d %v", code, got)
	}
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/users/"+user+"/awards", ""); code != http.StatusOK || got["total"] != float64(1) {
		t.Fatalf("授予记录 = %d %v", code, got)
	}
}

func TestPromotionHTTP(t *testing.T) {
	h := newServer(t)
	p := &domain.Product{Code: "promotion_http", Kind: domain.ProductMembershipCard, Title: "专业版会员卡", Level: 1, Duration: "P1M", Status: domain.ProductActive}
	if err := h.svc.CreateProduct(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	body := `{"name":"新客优惠","code":"WELCOME","product_ids":["` + p.ID + `"],"discount":{"type":"amount","amount_cents":1000},"conditions":{"min_level":1,"platforms":["web"],"min_version":"2.0.0","rules":[]},"total_limit":10,"once_per_user":true,"status":"disabled"}`
	code, created := h.do(t, http.MethodPost, "/admin/v1/billing/promotions", body)
	if code != http.StatusOK || created["status"] != "disabled" || created["discount"].(map[string]any)["amount_cents"] != float64(1000) {
		t.Fatalf("新建优惠默认停用 = %d %v", code, created)
	}
	id := created["id"].(string)
	sub := &domain.Product{Code: "promotion_http_sub", Kind: domain.ProductSubscription, Title: "订阅", Level: 1, Status: domain.ProductActive}
	if err := h.svc.CreateProduct(t.Context(), sub); err != nil {
		t.Fatal(err)
	}
	subBody := `{"name":"订阅优惠","product_ids":["` + sub.ID + `"],"discount":{"type":"percent","percent":20},"conditions":{"rules":[]},"total_limit":0,"once_per_user":false,"status":"disabled"}`
	if code, got := h.do(t, http.MethodPost, "/admin/v1/billing/promotions", subBody); code != http.StatusBadRequest || got["code"] != "promotion_product_not_card" {
		t.Fatalf("优惠不能选订阅商品 = %d %v", code, got)
	}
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
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/promotions/"+id, ""); code != http.StatusOK || got["conditions"].(map[string]any)["min_level"] != float64(1) || got["conditions"].(map[string]any)["min_version"] != "2.0.0" {
		t.Fatalf("优惠详情保留可选字段 = %d %v", code, got)
	}
}

func TestRedeemBatchHTTP(t *testing.T) {
	h := newServer(t)
	ctx := t.Context()
	body := `{"name":"活动码","purpose":"campaign","level":1,"duration":"P1M","code_count":2,"once_per_user":false,"settle_price_cents":100}`
	first, created := h.doRaw(t, http.MethodPost, "/admin/v1/billing/redeem-batches", body, "Idempotency-Key", "redeem-http")
	codes := created["codes"].([]any)
	if first.Code != http.StatusOK || first.Header().Get("Cache-Control") != "no-store" || len(codes) != 2 || created["codes_unavailable"] != false ||
		created["batch"].(map[string]any)["level"] != float64(1) {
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
	if _, err := h.svc.Redeem(ctx, user, codes[0].(string), domain.ClientContext{Platform: "web"}); err != nil {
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

	if level, err := h.svc.Level(ctx, user); err != nil || level != 1 {
		t.Fatalf("兑换已发放：%d %v", level, err)
	}
	if code, _ := h.do(t, http.MethodPost, "/admin/v1/billing/redeem-batches/"+id+"/void", `{"revoke":true,"reason":"渠道违约"}`); code != http.StatusAccepted {
		t.Fatalf("作废批次只受理任务 = %d", code)
	}
	if len(h.pub.AwardRevokes) != 1 {
		t.Fatalf("每个已兑换授予各有一个任务：%+v", h.pub.AwardRevokes)
	}
	if level, _ := h.svc.Level(ctx, user); level != 1 {
		t.Fatalf("HTTP 请求不同步收回：%d", level)
	}
	task := h.pub.AwardRevokes[0]
	if err := h.svc.RevokeAwardFromBatch(ctx, task.AwardID, task.BatchID, task.StaffID, task.Reason); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.RevokeAwardFromBatch(ctx, task.AwardID, task.BatchID, task.StaffID, task.Reason); err != nil {
		t.Fatal(err)
	}
	if code, got := h.do(t, http.MethodGet, "/admin/v1/billing/redeem-batches/"+id, ""); code != http.StatusOK || got["stats"].(map[string]any)["redeemed"] != float64(1) || got["stats"].(map[string]any)["revoked"] != float64(1) {
		t.Fatalf("批次收回进度 = %d %v", code, got)
	}
	if level, _ := h.svc.Level(ctx, user); level != 0 {
		t.Fatalf("任务完成后收回：%d", level)
	}
}
