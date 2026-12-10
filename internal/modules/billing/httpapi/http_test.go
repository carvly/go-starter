package httpapi_test

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/labstack/echo/v5"

	"app.local/internal/config"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
	"app.local/internal/modules/billing/events"
	"app.local/internal/modules/billing/httpapi"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/tracing"
)

const alice = "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f"

type harness struct {
	e       *echo.Echo
	svc     *domain.Service
	listing *domain.Listing
	pay     *domaintest.Checkout
	xpay    *domaintest.ConfirmingCheckout
	pub     *domaintest.Publisher
}

// newServer 用真实的前台 server（中间件链、校验器、错误处理）挂上本模块的操作；登录检查换成固定用户 alice，
// 请求头 X-Test-User 可以换成别的用户，值为 - 时按未登录拒绝。
func newServer(t *testing.T) *harness {
	t.Helper()
	store := domaintest.NewStore()
	pay, pub := &domaintest.Checkout{ChannelName: "wechatpay"}, &domaintest.Publisher{}
	xpay := &domaintest.ConfirmingCheckout{Inner: &domaintest.Checkout{ChannelName: "xpay"}}
	d := store.Deps()
	d.Publisher, d.Channels = pub, domain.NewChannels([]domain.Channel{pay, xpay}, []string{"wechatpay", "xpay"})
	d.Config = domain.Config{Location: time.UTC, OrderTTL: 30 * time.Minute, RedeemPlatforms: []string{"web"}}
	svc := domain.NewService(d)
	domaintest.Define(svc)
	auth := func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			user := alice
			if u := c.Request().Header.Get("X-Test-User"); u == "-" {
				return echo.NewHTTPError(http.StatusUnauthorized, "unauthorized")
			} else if u != "" {
				user = u
			}
			httpserver.SetUserSession(c, httpserver.UserSession{UserID: user})
			return next(c)
		}
	}
	e, err := httpserver.New(httpserver.Deps{
		Tracer: tracing.Disabled(),
		Logger: slog.New(slog.DiscardHandler),
		HTTP:   config.HTTPConfig{BodyLimitBytes: 1 << 20, RequestTimeout: 5 * time.Second, GlobalRateLimitPerSecond: 1000},
		CORS:   config.CORSConfig{AllowOrigins: []string{"https://example.com"}},
		Routes: []func(*echo.Group){func(g *echo.Group) {
			pass := func(next echo.HandlerFunc) echo.HandlerFunc { return next }
			httpapi.Register(g, httpapi.NewHandler(svc), httpapi.Middlewares{Auth: auth, RedeemByIP: pass, RedeemByUser: pass, CancelByUser: pass})
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	p := &domain.Product{
		Code: "plan_pro_card", Kind: domain.ProductNonRenewing, Title: "Pro 月卡", Period: "P1M", Status: domain.ProductActive,
		Grants: []domain.Grant{
			{Type: domain.GrantTier, Group: "plan", Level: 2},
			{Type: domain.GrantQuota, Key: "credits", Amount: 5000, Per: "P1M"},
		},
	}
	if err := svc.CreateProduct(ctx, p); err != nil {
		t.Fatal(err)
	}
	l := &domain.Listing{ProductID: p.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		Prices: []domain.Price{{Currency: "CNY", AmountCents: 5800}}}
	if err := svc.CreateListing(ctx, l); err != nil {
		t.Fatal(err)
	}
	return &harness{e: e, svc: svc, listing: l, pay: pay, xpay: xpay, pub: pub}
}

func (h *harness) do(t *testing.T, method, path, body string, headers ...string) (int, map[string]any) {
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
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return rec.Code, m
}

func TestCatalog(t *testing.T) {
	h := newServer(t)
	code, body := h.do(t, http.MethodGet, "/v1/billing/catalog?channels=wechatpay", "", "X-Client-Platform", "web")
	if code != http.StatusOK {
		t.Fatalf("catalog = %d %v", code, body)
	}
	groups := body["groups"].([]any)
	g := groups[0].(map[string]any)
	tier := g["tiers"].([]any)[0].(map[string]any)
	opt := tier["options"].([]any)[0].(map[string]any)
	if g["group"] != "plan" || g["current_level"] != float64(0) || tier["relation"] != "new" || tier["level"] != float64(2) ||
		opt["listing_id"] != h.listing.ID || opt["price_source"] != "merchant" || opt["external_ref"] != nil ||
		len(tier["grants"].([]any)) != 2 || len(body["addons"].([]any)) != 0 || len(body["quota"].([]any)) != 0 {
		t.Fatalf("catalog = %v", body)
	}
	if _, body := h.do(t, http.MethodGet, "/v1/billing/catalog?channels=alipay", ""); len(body["groups"].([]any)) != 0 {
		t.Errorf("客户端只声明了没有启用的渠道：%v", body)
	}
}

// items 取响应里的数组字段，每项是对象；结构不对时给出可读的失败信息，而不是 panic。
func items(t *testing.T, resp map[string]any, field string) []map[string]any {
	t.Helper()
	raw, ok := resp[field].([]any)
	if !ok {
		t.Fatalf("响应没有数组字段 %s：%v", field, resp)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, it := range raw {
		m, ok := it.(map[string]any)
		if !ok {
			t.Fatalf("%s 的元素不是对象：%v", field, it)
		}
		out = append(out, m)
	}
	return out
}

// str 取响应里的字符串字段，没有时失败。
func str(t *testing.T, resp map[string]any, field string) string {
	t.Helper()
	v, ok := resp[field].(string)
	if !ok {
		t.Fatalf("响应没有字符串字段 %s：%v", field, resp)
	}
	return v
}

func TestCreateOrder_Validation(t *testing.T) {
	h := newServer(t)
	body := `{"listing_id":"` + strings.ToUpper(h.listing.ID) + `"}`
	for _, c := range []struct {
		name, body string
		headers    []string
		code       int
		errCode    string
	}{
		{"缺少 Idempotency-Key", body, nil, http.StatusBadRequest, ""},
		{"不合法的 Idempotency-Key", body, []string{"Idempotency-Key", "has space"}, http.StatusBadRequest, "idempotency_key_invalid"},
		{"listing_id 不是 UUID", `{"listing_id":"nope"}`, []string{"Idempotency-Key", "k1"}, http.StatusBadRequest, "invalid_request"},
		{"上架项不存在", `{"listing_id":"` + uuid.NewV7().String() + `"}`, []string{"Idempotency-Key", "k2"}, http.StatusConflict, "listing_unavailable"},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, resp := h.do(t, http.MethodPost, "/v1/billing/orders", c.body, c.headers...)
			if code != c.code || c.errCode != "" && resp["code"] != c.errCode {
				t.Errorf("= %d %v, want %d %s", code, resp, c.code, c.errCode)
			}
		})
	}
}

func TestCreateOrder_Idempotency(t *testing.T) {
	h := newServer(t)
	// listing_id 大写也接受（UUID 不区分大小写）。
	body := `{"listing_id":"` + strings.ToUpper(h.listing.ID) + `"}`
	code, order := h.do(t, http.MethodPost, "/v1/billing/orders", body, "Idempotency-Key", "k1", "X-Client-Platform", "web")
	if code != http.StatusCreated || order["status"] != "pending" || order["amount_cents"] != float64(5800) ||
		len(str(t, order, "number")) != 26 || order["client_payload"] == nil {
		t.Fatalf("下单 = %d %v", code, order)
	}
	if code, again := h.do(t, http.MethodPost, "/v1/billing/orders", body, "Idempotency-Key", "k1"); code != http.StatusCreated || again["id"] != order["id"] {
		t.Errorf("同一个 Key 原样返回 = %d %v", code, again)
	}
	reused := `{"listing_id":"` + h.listing.ID + `","quantity":2}`
	if code, resp := h.do(t, http.MethodPost, "/v1/billing/orders", reused, "Idempotency-Key", "k1"); code != http.StatusConflict || resp["code"] != "idempotency_key_reused" {
		t.Errorf("同一个 Key 换参数 = %d %v", code, resp)
	}
}

// 下单、入账之后的查询接口：订单详情和列表、权益、余额。
func TestOrderLifecycle(t *testing.T) {
	h := newServer(t)
	code, order := h.do(t, http.MethodPost, "/v1/billing/orders", `{"listing_id":"`+h.listing.ID+`"}`, "Idempotency-Key", "k1")
	if code != http.StatusCreated {
		t.Fatalf("下单 = %d %v", code, order)
	}
	id := str(t, order, "id")
	if code, got := h.do(t, http.MethodGet, "/v1/billing/orders/"+id, ""); code != http.StatusOK || got["number"] != order["number"] {
		t.Errorf("查订单 = %d %v", code, got)
	}
	if code, _ := h.do(t, http.MethodGet, "/v1/billing/orders/"+id, "", "X-Test-User", uuid.NewV7().String()); code != http.StatusNotFound {
		t.Errorf("别人的订单 = %d, want 404", code)
	}
	if err := h.svc.ConfirmPayment(t.Context(), "wechatpay", id, domain.PaymentResult{ChannelTxnID: "t1", AmountCents: 5800, Currency: "CNY", PaidAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, got := h.do(t, http.MethodGet, "/v1/billing/orders/"+id, ""); got["status"] != "paid" || got["paid_at"] == nil || got["client_payload"] != nil {
		t.Errorf("已付订单不再返回调起参数：%v", got)
	}
	if code, list := h.do(t, http.MethodGet, "/v1/billing/orders?limit=10", ""); code != http.StatusOK || len(items(t, list, "items")) != 1 || list["next_cursor"] != nil {
		t.Errorf("订单列表 = %d %v", code, list)
	}
	if code, resp := h.do(t, http.MethodGet, "/v1/billing/orders?cursor=bad!", ""); code != http.StatusBadRequest || resp["code"] != "invalid_cursor" {
		t.Errorf("非法 cursor = %d %v", code, resp)
	}
	code, es := h.do(t, http.MethodGet, "/v1/billing/entitlements", "")
	if ents := items(t, es, "items"); code != http.StatusOK || len(ents) != 1 || ents[0]["level"] != float64(2) {
		t.Errorf("权益 = %d %v", code, es)
	}
	code, q := h.do(t, http.MethodGet, "/v1/billing/quota", "")
	bals := items(t, q, "items")
	if code != http.StatusOK || len(bals) != 1 || bals[0]["key"] != "credits" || bals[0]["total"] != float64(5000) ||
		bals[0]["by_kind"].(map[string]any)["period"] != float64(5000) || bals[0]["next_expiry"] == nil {
		t.Errorf("余额 = %d %v", code, q)
	}
}

func TestUsages(t *testing.T) {
	h := newServer(t)
	ctx := t.Context()
	if err := h.svc.CreateRate(ctx, &domain.Rate{MeterCode: "chat_tokens", Credits: 1, PerUnits: 1, EffectiveFrom: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := h.svc.RecordUsage(ctx, events.UsageRecorded{UsageID: uuid.NewV7().String(), UserID: alice, Meter: "chat_tokens", Quantity: 7, OccurredAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	code, page := h.do(t, http.MethodGet, "/v1/billing/quota/usages?limit=2", "")
	if code != http.StatusOK || len(page["items"].([]any)) != 2 || page["next_cursor"] == nil {
		t.Fatalf("扣减记录 = %d %v", code, page)
	}
	first := page["items"].([]any)[0].(map[string]any)
	if first["amount"] != float64(7) || first["overdraft"] != float64(7) || first["meter"] != "chat_tokens" {
		t.Errorf("没有余额时整笔记为欠额：%v", first)
	}
	_, rest := h.do(t, http.MethodGet, "/v1/billing/quota/usages?limit=2&cursor="+page["next_cursor"].(string), "")
	if len(rest["items"].([]any)) != 1 || rest["next_cursor"] != nil {
		t.Errorf("第二页 = %v", rest)
	}
	if _, q := h.do(t, http.MethodGet, "/v1/billing/quota", ""); q["items"].([]any)[0].(map[string]any)["debt"] != float64(21) {
		t.Errorf("欠额出现在余额里：%v", q)
	}
}

// 渠道通知不需要登录，请求体原样交给渠道验签，应答按渠道的要求写回。
func TestNotify(t *testing.T) {
	h := newServer(t)
	send := func(channel string, signed bool) *httptest.ResponseRecorder {
		raw := h.pay.Notify(domain.Notification{NotificationID: "evt-1", OrderNumber: domain.OrderNumber(uuid.NewV7().String())}, signed)
		req := httptest.NewRequest(http.MethodPost, "/v1/billing/notify/"+channel, strings.NewReader(string(raw.Body)))
		req.Header = raw.Header
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		req.Header.Set("X-Test-User", "-")
		rec := httptest.NewRecorder()
		h.e.ServeHTTP(rec, req)
		return rec
	}
	if rec := send("wechatpay", true); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 || len(h.pub.ChannelNotifications) != 1 {
		t.Fatalf("验签通过：%d %q", rec.Code, rec.Body)
	}
	if rec := send("wechatpay", false); rec.Code != http.StatusInternalServerError || rec.Body.String() != `{"code":"FAIL"}` {
		t.Fatalf("验签失败按渠道的格式应答：%d %q", rec.Code, rec.Body)
	}
	if rec := send("alipay", true); rec.Code != http.StatusBadRequest {
		t.Fatalf("没有启用的渠道：%d %q", rec.Code, rec.Body)
	}
}

// 配置通知地址时的 GET 校验：查询参数原样交给渠道，签名对时回写 echostr；不需要校验的渠道不接受 GET。
func TestNotify_VerifyEndpoint(t *testing.T) {
	h := newServer(t)
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Test-User", "-")
		rec := httptest.NewRecorder()
		h.e.ServeHTTP(rec, req)
		return rec
	}
	if rec := get("/v1/billing/notify/xpay?signature=valid&timestamp=1&nonce=n&echostr=e1"); rec.Code != http.StatusOK || rec.Body.String() != "e1" {
		t.Fatalf("校验通过：%d %q", rec.Code, rec.Body)
	}
	if rec := get("/v1/billing/notify/xpay?signature=bad&echostr=e1"); rec.Code != http.StatusForbidden {
		t.Fatalf("签名不对：%d %q", rec.Code, rec.Body)
	}
	if rec := get("/v1/billing/notify/wechatpay?echostr=e1"); rec.Code != http.StatusBadRequest {
		t.Fatalf("不需要校验的渠道按 spec 返回 400：%d %q", rec.Code, rec.Body)
	}
}

// 信号类推送按渠道的应答原样写回：HTTP 200，内容类型和内容由渠道决定（失败也在内容里）。
func TestNotify_SignalReplyPassesThrough(t *testing.T) {
	h := newServer(t)
	raw := h.xpay.Inner.Notify(domain.Notification{Kind: domain.NotificationSignal, NotificationID: "d1",
		OrderNumber: domain.OrderNumber(uuid.NewV7().String())}, true)
	req := httptest.NewRequest(http.MethodPost, "/v1/billing/notify/xpay?nonce=n1", strings.NewReader(string(raw.Body)))
	req.Header = raw.Header
	req.Header.Set("X-Test-User", "-")
	rec := httptest.NewRecorder()
	h.e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get(echo.HeaderContentType) != "application/json" || rec.Body.String() != `{"ErrCode":1}` {
		t.Fatalf("找不到订单的信号回失败，仍是 200：%d %q %q", rec.Code, rec.Header().Get(echo.HeaderContentType), rec.Body)
	}
}

// wechat_login_code 作为付款人凭据交给渠道：没有或不是本人的时返回 409 payer_identity_required。
func TestCreateOrder_WeChatLoginCode(t *testing.T) {
	h := newServer(t)
	ctx := t.Context()
	p := &domain.Product{Code: "topup", Kind: domain.ProductConsumable, Title: "充值", Status: domain.ProductActive,
		Grants: []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 100, Kind: domain.BucketTopup}}}
	if err := h.svc.CreateProduct(ctx, p); err != nil {
		t.Fatal(err)
	}
	l := &domain.Listing{ProductID: p.ID, Channel: "xpay", ExternalRef: map[string]string{"productId": "item-1"},
		PriceSource: domain.PriceMerchant, Status: domain.ListingActive, Prices: []domain.Price{{Currency: "CNY", AmountCents: 600}}}
	if err := h.svc.CreateListing(ctx, l); err != nil {
		t.Fatal(err)
	}
	// 我方定价时渠道标识（道具 ID）只给服务端签名用，商品列表不返回。
	_, cat := h.do(t, http.MethodGet, "/v1/billing/catalog?channels=xpay", "")
	addons := cat["addons"].([]any)
	if len(addons) != 1 {
		t.Fatalf("catalog = %v", cat)
	}
	if opt := addons[0].(map[string]any)["options"].([]any)[0].(map[string]any); opt["external_ref"] != nil {
		t.Fatalf("我方定价的上架项返回了 external_ref：%v", opt)
	}
	code, body := h.do(t, http.MethodPost, "/v1/billing/orders", `{"listing_id":"`+l.ID+`"}`, "Idempotency-Key", "k1")
	if code != http.StatusConflict || body["code"] != "payer_identity_required" {
		t.Fatalf("没有 wx.login code：%d %v", code, body)
	}
	code, body = h.do(t, http.MethodPost, "/v1/billing/orders", `{"listing_id":"`+l.ID+`","wechat_login_code":" code-`+alice+` "}`,
		"Idempotency-Key", "k2")
	if code != http.StatusCreated || body["client_payload"] == nil {
		t.Fatalf("本人的 code：%d %v", code, body)
	}
}

// 持有 Pro 时 Max 的关系是 upgrade，按原价下单买一张新卡（kind=purchase），与当前档位并行。
func TestCatalog_HigherTierIsPurchase(t *testing.T) {
	h := newServer(t)
	ctx := t.Context()
	code, order := h.do(t, http.MethodPost, "/v1/billing/orders", `{"listing_id":"`+h.listing.ID+`"}`, "Idempotency-Key", "k1")
	if code != http.StatusCreated {
		t.Fatalf("下单 = %d %v", code, order)
	}
	if order["kind"] != "purchase" || order["refunded_cents"] != float64(0) {
		t.Fatalf("普通购买：%v", order)
	}
	if err := h.svc.ConfirmPayment(ctx, "wechatpay", str(t, order, "id"), domain.PaymentResult{ChannelTxnID: "t1", AmountCents: 5800, Currency: "CNY", PaidAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	maxCard := domain.Product{Code: "plan_max_card", Kind: domain.ProductNonRenewing, Title: "Max 月卡", Period: "P1M", Status: domain.ProductActive,
		Grants: []domain.Grant{{Type: domain.GrantTier, Group: "plan", Level: 3}}}
	if err := h.svc.CreateProduct(ctx, &maxCard); err != nil {
		t.Fatal(err)
	}
	l := &domain.Listing{ProductID: maxCard.ID, Channel: "wechatpay", PriceSource: domain.PriceMerchant, Status: domain.ListingActive,
		Prices: []domain.Price{{Currency: "CNY", AmountCents: 9800}}}
	if err := h.svc.CreateListing(ctx, l); err != nil {
		t.Fatal(err)
	}
	_, body := h.do(t, http.MethodGet, "/v1/billing/catalog?channels=wechatpay", "", "X-Client-Platform", "web")
	var upgrade map[string]any
	for _, tier := range items(t, items(t, body, "groups")[0], "tiers") {
		if tier["level"] == float64(3) {
			upgrade = tier
		}
	}
	if upgrade["relation"] != "upgrade" || upgrade["eligible"] != true {
		t.Fatalf("Max 是升级、能买：%v", upgrade)
	}
	code, up := h.do(t, http.MethodPost, "/v1/billing/orders", `{"listing_id":"`+l.ID+`"}`, "Idempotency-Key", "k2")
	if code != http.StatusCreated || up["kind"] != "purchase" || up["amount_cents"] != float64(9800) {
		t.Fatalf("按原价购买 = %d %v", code, up)
	}
}

// 免费试用：独立于商品列表列出能领的试用（档位组、时长、内容），按档位组领取，领过后不再列出、再领返回 trial_used；商品列表
// 不再带试用。
func TestTrial(t *testing.T) {
	h := newServer(t)
	ctx := t.Context()
	if err := h.svc.CreateTrial(ctx, &domain.Trial{ProductID: h.listing.ProductID, Duration: "P3D", Status: domain.TrialActive}); err != nil {
		t.Fatal(err)
	}
	_, cat := h.do(t, http.MethodGet, "/v1/billing/catalog", "", "X-Client-Platform", "web")
	if tier := items(t, items(t, cat, "groups")[0], "tiers")[0]; tier["trial_duration"] != nil || tier["trial_available"] != nil {
		t.Fatalf("商品列表不带试用：%v", tier)
	}
	code, list := h.do(t, http.MethodGet, "/v1/billing/trials", "", "X-Client-Platform", "web")
	trials := items(t, list, "items")
	if code != http.StatusOK || len(trials) != 1 || trials[0]["tier_group"] != "plan" || trials[0]["level"] != float64(2) ||
		trials[0]["duration"] != "P3D" || trials[0]["product_code"] != "plan_pro_card" || len(trials[0]["grants"].([]any)) == 0 {
		t.Fatalf("能领的试用 = %d %v", code, list)
	}
	code, award := h.do(t, http.MethodPost, "/v1/billing/trials", `{"tier_group":"plan"}`)
	if code != http.StatusCreated || award["source"] != "trial" || award["product_code"] != "plan_pro_card" {
		t.Fatalf("领取 = %d %v", code, award)
	}
	if _, list := h.do(t, http.MethodGet, "/v1/billing/trials", ""); len(items(t, list, "items")) != 0 {
		t.Errorf("领过不再列出：%v", list)
	}
	if code, resp := h.do(t, http.MethodPost, "/v1/billing/trials", `{"tier_group":"plan"}`); code != http.StatusConflict || resp["code"] != "trial_used" {
		t.Errorf("再次领取 = %d %v", code, resp)
	}
	if code, resp := h.do(t, http.MethodPost, "/v1/billing/trials", `{"tier_group":"team"}`); code != http.StatusConflict || resp["code"] != "trial_unavailable" {
		t.Errorf("没有试用的档位组 = %d %v", code, resp)
	}
	if code, resp := h.do(t, http.MethodPost, "/v1/billing/trials", `{}`); code != http.StatusBadRequest {
		t.Errorf("缺少 tier_group = %d %v", code, resp)
	}
}

// 取消订单：未登录 401，别人的订单 404；待支付的在渠道关单后返回 closed，已支付的原样返回 paid。
func TestCancelOrder(t *testing.T) {
	h := newServer(t)
	code, o := h.do(t, http.MethodPost, "/v1/billing/orders", `{"listing_id":"`+h.listing.ID+`"}`, "Idempotency-Key", "k-cancel")
	if code != http.StatusCreated {
		t.Fatalf("下单 = %d %v", code, o)
	}
	path := "/v1/billing/orders/" + o["id"].(string) + "/cancel"
	if code, _ := h.do(t, http.MethodPost, path, "", "X-Test-User", "-"); code != http.StatusUnauthorized {
		t.Errorf("未登录 = %d", code)
	}
	if code, _ := h.do(t, http.MethodPost, path, "", "X-Test-User", "01936f3e-0000-7c4d-9e5f-0a1b2c3d4e5f"); code != http.StatusNotFound {
		t.Errorf("别人的订单 = %d", code)
	}
	if code, got := h.do(t, http.MethodPost, path, ""); code != http.StatusOK || got["status"] != "closed" || len(h.pay.Closed) != 1 {
		t.Fatalf("取消 = %d %v %v", code, got, h.pay.Closed)
	}
	if code, got := h.do(t, http.MethodPost, path, ""); code != http.StatusOK || got["status"] != "closed" {
		t.Fatalf("再次取消 = %d %v", code, got)
	}
}

// 兑换码：web 上兑换得到授予；App 端不提供；码不对返回 redeem_code_invalid。
func TestRedeem(t *testing.T) {
	h := newServer(t)
	_, codes, err := h.svc.CreateRedeemBatch(t.Context(), domain.RedeemBatchInput{
		Name: "卡密", Purpose: domain.RedeemDistribution, ProductID: h.listing.ProductID, CodeCount: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"code":"` + strings.ToLower(codes[0]) + `"}`
	if code, resp := h.do(t, http.MethodPost, "/v1/billing/redeem", body, "X-Client-Platform", "ios"); code != http.StatusForbidden || resp["code"] != "redeem_unavailable" {
		t.Errorf("App 端 = %d %v", code, resp)
	}
	code, award := h.do(t, http.MethodPost, "/v1/billing/redeem", body, "X-Client-Platform", "web")
	if code != http.StatusCreated || award["source"] != "redeem" || award["product_code"] != "plan_pro_card" || award["quantity"] != float64(1) {
		t.Fatalf("兑换 = %d %v", code, award)
	}
	if code, resp := h.do(t, http.MethodPost, "/v1/billing/redeem", `{"code":"AAAA-BBBB-CCCC-DDDD"}`, "X-Client-Platform", "web"); code != http.StatusBadRequest || resp["code"] != "redeem_code_invalid" {
		t.Errorf("无效的码 = %d %v", code, resp)
	}
}

// 优惠：商品列表给出自动适用的优惠价；下单带优惠码按码算，订单返回原价、减了多少和优惠码。
func TestPromotion(t *testing.T) {
	h := newServer(t)
	ctx := t.Context()
	for _, p := range []*domain.Promotion{
		{Name: "首单八折", ProductIDs: []string{h.listing.ProductID}, Status: domain.PromotionActive, Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 20}},
		{Name: "直播间", Code: "LIVE", ProductIDs: []string{h.listing.ProductID}, Status: domain.PromotionActive, Discount: domain.Discount{Type: domain.DiscountAmount, Amounts: map[string]int64{"CNY": 800}}},
	} {
		if err := h.svc.CreatePromotion(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	_, cat := h.do(t, http.MethodGet, "/v1/billing/catalog", "", "X-Client-Platform", "web")
	opt := items(t, items(t, items(t, cat, "groups")[0], "tiers")[0], "options")[0]
	promo := items(t, opt, "promotion_prices")[0]
	if promo["amount_cents"] != float64(4640) || promo["promotion_name"] != "首单八折" {
		t.Fatalf("优惠价：%v", opt)
	}
	code, order := h.do(t, http.MethodPost, "/v1/billing/orders", `{"listing_id":"`+h.listing.ID+`","promotion_code":"live"}`, "Idempotency-Key", "k1")
	if code != http.StatusCreated || order["list_amount_cents"] != float64(5800) || order["amount_cents"] != float64(5000) ||
		order["discount_cents"] != float64(800) || order["promotion_code"] != "LIVE" {
		t.Fatalf("下单 = %d %v", code, order)
	}
	if code, resp := h.do(t, http.MethodPost, "/v1/billing/orders", `{"listing_id":"`+h.listing.ID+`","promotion_code":"NOPE"}`, "Idempotency-Key", "k2"); code != http.StatusConflict || resp["code"] != "promotion_invalid" {
		t.Errorf("无效的优惠码 = %d %v", code, resp)
	}
}

// 余额按种类分开返回，包括授予（award）这类不在商品 grants 里的种类，各项之和等于 total。
func TestQuota_ByKind(t *testing.T) {
	h := newServer(t)
	ctx := t.Context()
	addon := &domain.Product{Code: "addon_credits", Kind: domain.ProductConsumable, Title: "加油包", Status: domain.ProductActive,
		Grants: []domain.Grant{{Type: domain.GrantQuota, Key: "credits", Amount: 300}}}
	if err := h.svc.CreateProduct(ctx, addon); err != nil {
		t.Fatal(err)
	}
	_, codes, err := h.svc.CreateRedeemBatch(ctx, domain.RedeemBatchInput{Name: "送", Purpose: domain.RedeemCampaign, ProductID: addon.ID, CodeCount: 1})
	if err != nil {
		t.Fatal(err)
	}
	if code, resp := h.do(t, http.MethodPost, "/v1/billing/redeem", `{"code":"`+codes[0]+`"}`, "X-Client-Platform", "web"); code != http.StatusCreated {
		t.Fatalf("兑换 = %d %v", code, resp)
	}
	code, q := h.do(t, http.MethodGet, "/v1/billing/quota", "")
	bal := items(t, q, "items")[0]
	byKind, _ := bal["by_kind"].(map[string]any)
	if code != http.StatusOK || byKind["award"] != float64(300) || bal["total"] != float64(300) || len(byKind) != 1 {
		t.Fatalf("余额 = %d %v", code, q)
	}
}

func TestSubscriptionHTTPAuthAndValidation(t *testing.T) {
	h := newServer(t)
	for _, path := range []string{"/v1/billing/subscriptions", "/v1/billing/subscriptions/" + uuid.NewV7().String()} {
		if code, _ := h.do(t, http.MethodGet, path, "", "X-Test-User", "-"); code != http.StatusUnauthorized {
			t.Errorf("未登录 GET %s = %d, want 401", path, code)
		}
	}
	if code, body := h.do(t, http.MethodGet, "/v1/billing/subscriptions", ""); code != http.StatusOK || len(items(t, body, "items")) != 0 {
		t.Fatalf("订阅列表 = %d %v", code, body)
	}
	if code, _ := h.do(t, http.MethodPost, "/v1/billing/purchases/apple", `{}`, "X-Test-User", "-"); code != http.StatusUnauthorized {
		t.Fatalf("未登录提交购买 = %d, want 401", code)
	}
	for _, body := range []string{`{}`, `{"signed_transaction":""}`, `{"signed_transaction":"` + strings.Repeat("x", 32769) + `"}`} {
		if code, resp := h.do(t, http.MethodPost, "/v1/billing/purchases/apple", body); code != http.StatusBadRequest || resp["code"] != "invalid_request" {
			t.Errorf("购买请求校验 = %d %v", code, resp)
		}
	}
}
