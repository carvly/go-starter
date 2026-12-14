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

	"app.local/api"
	"app.local/internal/config"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
	"app.local/internal/modules/billing/httpapi"
	"app.local/internal/platform/apispec"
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
	d.Config = domain.Config{Location: time.UTC, OrderTTL: 30 * time.Minute, RedeemPlatforms: []string{"web"}, Currency: "CNY"}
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
	ops, err := apispec.ParseAPIOperations(api.OpenAPISpec)
	if err != nil {
		t.Fatal(err)
	}
	e, err := httpserver.New(httpserver.Deps{
		Operations: ops,
		Tracer:     tracing.Disabled(),
		Logger:     slog.New(slog.DiscardHandler),
		HTTP:       config.HTTPConfig{BodyLimitBytes: 1 << 20, RequestTimeout: 5 * time.Second, GlobalRateLimitPerSecond: 1000},
		CORS:       config.CORSConfig{AllowOrigins: []string{"https://example.com"}},
		Routes: []func(*echo.Group){func(g *echo.Group) {
			pass := func(next echo.HandlerFunc) echo.HandlerFunc { return next }
			httpapi.Register(g, httpapi.NewHandler(svc), httpapi.Middlewares{Auth: auth, RedeemByIP: pass, RedeemByUser: pass, CancelByUser: pass})
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{e: e, svc: svc, pay: pay, xpay: xpay, pub: pub}
	h.listing = h.card(t, "pro_card", 2, "wechatpay", 5800)
	return h
}

// card 建一张已发布的会员卡（P1M）和它在 channel 上的我方定价上架项。
func (h *harness) card(t *testing.T, code string, level int, channel string, cents int64) *domain.Listing {
	t.Helper()
	ctx := t.Context()
	p := &domain.Product{Code: code, Kind: domain.ProductMembershipCard, Title: code, Level: level, Duration: "P1M", Status: domain.ProductActive}
	if err := h.svc.CreateProduct(ctx, p); err != nil {
		t.Fatal(err)
	}
	l := &domain.Listing{ProductID: p.ID, Channel: channel, PriceSource: domain.PriceMerchant, Status: domain.ListingActive, AmountCents: cents}
	if channel == "xpay" {
		l.ExternalRef = map[string]string{"productId": "item-" + code}
	}
	if err := h.svc.CreateListing(ctx, l); err != nil {
		t.Fatal(err)
	}
	return l
}

// buy 下单并入账一笔上架项。
func (h *harness) buy(t *testing.T, l *domain.Listing, key string) map[string]any {
	t.Helper()
	code, order := h.do(t, http.MethodPost, "/v1/billing/orders", `{"listing_id":"`+l.ID+`"}`, "Idempotency-Key", key)
	if code != http.StatusCreated {
		t.Fatalf("下单 = %d %v", code, order)
	}
	if err := h.svc.ConfirmPayment(t.Context(), l.Channel, str(t, order, "id"), domain.PaymentResult{
		ChannelTxnID: "t-" + key, AmountCents: l.AmountCents, Currency: "CNY", PaidAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	return order
}

// do 发一个请求，默认是电脑浏览器（X-Client-Platform: web、X-Client-OS: macos），headers 覆盖默认值。
func (h *harness) do(t *testing.T, method, path, body string, headers ...string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	}
	req.Header.Set("X-Client-Platform", "web")
	req.Header.Set("X-Client-OS", "macos")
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
	if code != http.StatusOK || body["currency"] != "CNY" {
		t.Fatalf("catalog = %d %v", code, body)
	}
	item := items(t, body, "items")[0]
	opt := items(t, item, "options")[0]
	if item["kind"] != "membership_card" || item["level"] != float64(2) || item["level_title"] == "" || item["duration"] != "P1M" ||
		item["purchasable"] != true || item["unavailable_reason"] != nil ||
		opt["listing_id"] != h.listing.ID || opt["price_source"] != "merchant" || opt["amount_cents"] != float64(5800) ||
		opt["external_ref"] != nil || opt["promotion_price"] != nil {
		t.Fatalf("catalog = %v", body)
	}
	if _, body := h.do(t, http.MethodGet, "/v1/billing/catalog?channels=alipay", ""); len(items(t, body, "items")) != 0 {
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

// 支付环境从请求头推出：系统取 X-Client-OS，网页在不在微信里看 User-Agent；网页没带系统时商品列表和下单都返回 400
// client_os_required。
func TestPaymentEnvFromHeaders(t *testing.T) {
	h := newServer(t)
	const wechatUA = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) Mobile/15E148 MicroMessenger/8.0.50 NetType/WIFI"
	code, _ := h.do(t, http.MethodPost, "/v1/billing/orders", `{"listing_id":"`+h.listing.ID+`"}`, "Idempotency-Key", "k1",
		"X-Client-OS", "ios", "User-Agent", wechatUA)
	if code != http.StatusCreated || h.pay.Requests[0].Scene != string(domain.EnvWeChatMobileWeb) {
		t.Fatalf("手机微信里的网页：%d %+v", code, h.pay.Requests)
	}
	code, _ = h.do(t, http.MethodPost, "/v1/billing/orders", `{"listing_id":"`+h.listing.ID+`"}`, "Idempotency-Key", "k2", "X-Client-OS", "android")
	if code != http.StatusCreated || h.pay.Requests[1].Scene != string(domain.EnvMobileWeb) {
		t.Fatalf("手机浏览器：%d %+v", code, h.pay.Requests)
	}
	for _, path := range []string{"/v1/billing/catalog", "/v1/billing/orders"} {
		method, body := http.MethodGet, ""
		if path == "/v1/billing/orders" {
			method, body = http.MethodPost, `{"listing_id":"`+h.listing.ID+`"}`
		}
		if code, resp := h.do(t, method, path, body, "Idempotency-Key", "k3", "X-Client-OS", "symbian"); code != http.StatusBadRequest || resp["code"] != "client_os_required" {
			t.Errorf("%s 系统不在词表里 = %d %v", path, code, resp)
		}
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

// 下单、入账之后的查询接口：订单详情和列表、当前会员。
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
	code, m := h.do(t, http.MethodGet, "/v1/billing/membership", "")
	current := items(t, m, "current")
	if code != http.StatusOK || m["level"] != float64(2) || m["level_title"] == "" || m["valid_until"] == nil ||
		len(current) != 1 || current[0]["source"] != "order" || len(items(t, m, "queued")) != 0 || len(items(t, m, "subscriptions")) != 0 {
		t.Errorf("当前会员 = %d %v", code, m)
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
	l := h.card(t, "pro_mini", 2, "xpay", 600)
	// 我方定价时渠道标识（道具 ID）只给服务端签名用，商品列表不返回。
	_, cat := h.do(t, http.MethodGet, "/v1/billing/catalog?channels=xpay", "")
	cards := items(t, cat, "items")
	if len(cards) != 1 {
		t.Fatalf("catalog = %v", cat)
	}
	if opt := items(t, cards[0], "options")[0]; opt["external_ref"] != nil {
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

// 商品列表带判断函数的结果：持有 2 级的卡时，3 级的卡能买（立即生效），1 级的卡不能买（等当前级别用完），下单返回同样的
// 错误码；同级的卡买了排在后面，出现在当前会员的排队里。
func TestCatalog_Judgement(t *testing.T) {
	h := newServer(t)
	h.buy(t, h.listing, "k1")
	higher := h.card(t, "max_card", 3, "wechatpay", 9800)
	lower := h.card(t, "basic_card", 1, "wechatpay", 1800)
	_, body := h.do(t, http.MethodGet, "/v1/billing/catalog?channels=wechatpay", "", "X-Client-Platform", "web")
	byLevel := map[float64]map[string]any{}
	for _, it := range items(t, body, "items") {
		byLevel[it["level"].(float64)] = it
	}
	if byLevel[3]["purchasable"] != true || byLevel[1]["purchasable"] != false ||
		byLevel[1]["unavailable_reason"] != "plan_change_unsupported" || byLevel[1]["unavailable_message"] == nil {
		t.Fatalf("判断结果：%v", body)
	}
	if code, resp := h.do(t, http.MethodPost, "/v1/billing/orders", `{"listing_id":"`+lower.ID+`"}`, "Idempotency-Key", "k2"); code != http.StatusConflict || resp["code"] != "plan_change_unsupported" {
		t.Fatalf("买更低的级别 = %d %v", code, resp)
	}
	if code, up := h.do(t, http.MethodPost, "/v1/billing/orders", `{"listing_id":"`+higher.ID+`"}`, "Idempotency-Key", "k3"); code != http.StatusCreated || up["kind"] != "purchase" || up["amount_cents"] != float64(9800) {
		t.Fatalf("买更高的级别 = %d %v", code, up)
	}
	h.buy(t, h.listing, "k4")
	_, m := h.do(t, http.MethodGet, "/v1/billing/membership", "")
	queued := items(t, m, "queued")
	if m["level"] != float64(2) || len(queued) != 1 || queued[0]["level"] != float64(2) || queued[0]["waiting_for"] != "membership" {
		t.Fatalf("同级的卡排在后面：%v", m)
	}
}

// 免费试用：全项目一份设置。没开放时不能领；开放后能领（立即生效），领过后再看是 trial_used，再领返回 409 trial_used。
func TestTrial(t *testing.T) {
	h := newServer(t)
	code, trial := h.do(t, http.MethodGet, "/v1/billing/trial", "", "X-Client-Platform", "web")
	if code != http.StatusOK || trial["enabled"] != false || trial["available"] != false || trial["unavailable_reason"] != "trial_unavailable" {
		t.Fatalf("没开放的试用 = %d %v", code, trial)
	}
	if err := h.svc.SaveTrial(t.Context(), &domain.Trial{Enabled: true, Level: 2, Duration: "P3D"}); err != nil {
		t.Fatal(err)
	}
	code, trial = h.do(t, http.MethodGet, "/v1/billing/trial", "", "X-Client-Platform", "web")
	if code != http.StatusOK || trial["available"] != true || trial["level"] != float64(2) || trial["level_title"] == nil ||
		trial["duration"] != "P3D" || trial["unavailable_reason"] != nil {
		t.Fatalf("能领的试用 = %d %v", code, trial)
	}
	code, award := h.do(t, http.MethodPost, "/v1/billing/trial", "")
	if code != http.StatusCreated || award["source"] != "trial" || award["level"] != float64(2) || award["duration"] != "P3D" {
		t.Fatalf("领取 = %d %v", code, award)
	}
	if _, trial := h.do(t, http.MethodGet, "/v1/billing/trial", ""); trial["available"] != false || trial["unavailable_reason"] != "trial_used" {
		t.Errorf("领过之后：%v", trial)
	}
	if code, resp := h.do(t, http.MethodPost, "/v1/billing/trial", ""); code != http.StatusConflict || resp["code"] != "trial_used" {
		t.Errorf("再次领取 = %d %v", code, resp)
	}
	if _, m := h.do(t, http.MethodGet, "/v1/billing/membership", ""); m["level"] != float64(2) || items(t, m, "current")[0]["source"] != "award" {
		t.Errorf("试用立即生效：%v", m)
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
		Name: "卡密", Purpose: domain.RedeemDistribution, Level: 2, Duration: "P1M", CodeCount: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"code":"` + strings.ToLower(codes[0]) + `"}`
	if code, resp := h.do(t, http.MethodPost, "/v1/billing/redeem", body, "X-Client-Platform", "ios"); code != http.StatusForbidden || resp["code"] != "redeem_unavailable" {
		t.Errorf("App 端 = %d %v", code, resp)
	}
	code, award := h.do(t, http.MethodPost, "/v1/billing/redeem", body, "X-Client-Platform", "web")
	if code != http.StatusCreated || award["source"] != "redeem" || award["level"] != float64(2) || award["duration"] != "P1M" || award["level_title"] == "" {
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
		{Name: "直播间", Code: "LIVE", ProductIDs: []string{h.listing.ProductID}, Status: domain.PromotionActive, Discount: domain.Discount{Type: domain.DiscountAmount, AmountCents: 800}},
	} {
		if err := h.svc.CreatePromotion(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	_, cat := h.do(t, http.MethodGet, "/v1/billing/catalog", "", "X-Client-Platform", "web")
	opt := items(t, items(t, cat, "items")[0], "options")[0]
	promo, _ := opt["promotion_price"].(map[string]any)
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
