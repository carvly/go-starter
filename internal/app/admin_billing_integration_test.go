//go:build integration

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v5"

	"app.local/internal/kit/page"
	billing "app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
	staff "app.local/internal/modules/staff/domain"
	"app.local/internal/platform/dbtx"
	"app.local/internal/platform/httpserver"
	"app.local/internal/platform/payment/wechatpay/wechatpaytest"
	"app.local/internal/platform/postgres/pgtest"
	"app.local/internal/platform/queue"
)

type billingAdminHarness struct {
	t        *testing.T
	ctx      context.Context
	pool     *pgxpool.Pool
	mods     *Modules
	admin    *echo.Echo
	pay      *wechatpaytest.Server
	listener *tierListener
}

func newBillingAdminHarness(t *testing.T) *billingAdminHarness {
	t.Helper()
	pay := wechatpaytest.NewServer(t)
	for k, v := range map[string]string{
		"WECHATPAY_MCH_ID": wechatpaytest.MchID, "WECHATPAY_API_V3_KEY": wechatpaytest.APIv3Key,
		"WECHATPAY_PRIVATE_KEY": wechatpaytest.PrivateKey(), "WECHATPAY_CERT_SERIAL": wechatpaytest.CertSerial,
		"WECHATPAY_PUBLIC_KEY_ID": wechatpaytest.PublicKeyID, "WECHATPAY_PUBLIC_KEY": wechatpaytest.PublicKey(),
		"WECHATPAY_APP_IDS": "native:wxweb", "WECHATPAY_NOTIFY_URL": "https://api.example.com/v1/billing/notify/wechatpay",
		"WECHATPAY_BASE_URL": pay.URL,
	} {
		t.Setenv(k, v)
	}
	in := newZeroInfra()
	pool := pgtest.Pool(t, migrationSources()...)
	in.Pool, in.DBTx = pool, dbtx.NewHandle(pool)
	insertClient, err := queue.NewClient(pool, nil, nil, in.Logger, in.Tracer)
	if err != nil {
		t.Fatal(err)
	}
	in.Queue = queue.NewInserter(insertClient, in.DBTx)
	in.Config.HTTP.AdminOrigin = "https://admin.example.com"
	mods := buildModules(in, testModuleConfigs(t))
	domaintest.Define(mods.Billing.Service)
	listener := &tierListener{version: map[string]int64{}, level: map[string]int{}, applied: map[string]int{}}
	mods.Billing.AddEntitlementListener(listener)
	admin, err := httpserver.NewAdmin(adminServerDeps(in, mods))
	if err != nil {
		t.Fatal(err)
	}
	workClient, err := queue.NewClient(pool, newWorkers(mods), nil, in.Logger, in.Tracer)
	if err != nil {
		t.Fatal(err)
	}
	if err := workClient.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = workClient.Stop(context.WithoutCancel(t.Context())) })
	return &billingAdminHarness{t: t, ctx: t.Context(), pool: pool, mods: mods, admin: admin, pay: pay, listener: listener}
}

func (h *billingAdminHarness) staff(username string, permissions ...string) (string, string) {
	h.t.Helper()
	a, temp, err := h.mods.Staff.Service.CreateAccount(h.ctx, staff.CreateAccountInput{Username: username})
	if err != nil {
		h.t.Fatal(err)
	}
	role, err := h.mods.Staff.Service.CreateRole(h.ctx, username+"-role", "")
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.mods.Staff.Service.SetRolePermissions(h.ctx, role.ID, permissions); err != nil {
		h.t.Fatal(err)
	}
	if err := h.mods.Staff.Service.BindRoles(h.ctx, a.ID, []string{role.ID}); err != nil {
		h.t.Fatal(err)
	}
	token, _, err := h.mods.Staff.Service.Login(h.ctx, staff.LoginInput{Username: username, Password: temp})
	if err != nil {
		h.t.Fatal(err)
	}
	principal, err := h.mods.Staff.Service.Authenticate(h.ctx, token)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.mods.Staff.Service.ChangePassword(h.ctx, principal, temp, username+"-long-password"); err != nil {
		h.t.Fatal(err)
	}
	return a.ID, token
}

func (h *billingAdminHarness) call(method, path, cookie, body string, headers ...string) (int, map[string]any) {
	h.t.Helper()
	req := httptest.NewRequest(method, "https://admin.example.com"+path, strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.Header.Set("Origin", "https://admin.example.com")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "__Host-admin_session", Value: cookie})
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.admin.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func (h *billingAdminHarness) wait(what string, condition func() (bool, error)) {
	h.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		ok, err := condition()
		if err != nil {
			h.t.Fatalf("%s：%v", what, err)
		}
		if ok {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("等待%s超时", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (h *billingAdminHarness) user() string {
	h.t.Helper()
	id := uuid.NewV7().String()
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO users (id, display_name, last_login_at, signup_client) VALUES ($1, '计费验收', now(), 'web')`, id); err != nil {
		h.t.Fatal(err)
	}
	return id
}

func (h *billingAdminHarness) product(code string, grants ...billing.Grant) *billing.Product {
	h.t.Helper()
	p := &billing.Product{Code: code, Kind: billing.ProductConsumable, Title: code, Status: billing.ProductActive, Grants: grants}
	if err := h.mods.Billing.Service.CreateProduct(h.ctx, p); err != nil {
		h.t.Fatal(err)
	}
	return p
}

func (h *billingAdminHarness) order(user string, p *billing.Product, amount int64) *billing.Order {
	h.t.Helper()
	l := &billing.Listing{ProductID: p.ID, Channel: "wechatpay", PriceSource: billing.PriceMerchant, Status: billing.ListingActive,
		Prices: []billing.Price{{Currency: "CNY", AmountCents: amount}}}
	if err := h.mods.Billing.Service.CreateListing(h.ctx, l); err != nil {
		h.t.Fatal(err)
	}
	o, err := h.mods.Billing.Service.CreateOrder(h.ctx, user, billing.CreateOrderInput{ListingID: l.ID, Quantity: 1,
		IdempotencyKey: uuid.NewV7().String(), Client: billing.ClientContext{Platform: "web"}})
	if err != nil {
		h.t.Fatal(err)
	}
	return o
}

func (h *billingAdminHarness) paidOrder(user string, p *billing.Product, amount int64) *billing.Order {
	h.t.Helper()
	o := h.order(user, p, amount)
	transaction := wechatpaytest.Paid("wxweb", o.Number(), uuid.NewV7().String(), amount, time.Now())
	h.pay.Pay(transaction)
	header, body := wechatpaytest.Notification(uuid.NewV7().String(), transaction)
	ack, err := h.mods.Billing.Service.ReceiveNotification(h.ctx, "wechatpay", billing.RawNotification{Header: header, Body: body})
	if err != nil || ack.Status != http.StatusNoContent {
		h.t.Fatalf("支付通知：%+v %v", ack, err)
	}
	h.wait("订单入账", func() (bool, error) {
		got, err := h.mods.Billing.Service.Order(h.ctx, user, o.ID)
		return got != nil && got.Status == billing.OrderPaid, err
	})
	return o
}

func (h *billingAdminHarness) issue(orderID string, status billing.IssueStatus) *billing.Issue {
	h.t.Helper()
	p, _ := page.New(1, 100)
	result, err := h.mods.Billing.Service.PageIssues(h.ctx, billing.IssueFilter{Status: []billing.IssueStatus{status}}, p)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, issue := range result.Items {
		if issue.OrderID == orderID {
			return issue
		}
	}
	return nil
}

func TestBillingAdmin_AcceptanceFlow(t *testing.T) {
	h := newBillingAdminHarness(t)
	svc := h.mods.Billing.Service
	_, reader := h.staff("reader", "billing_order:read")
	_, operator := h.staff("operator",
		"billing_order:read", "billing_order:operate", "billing_refund:read", "billing_refund:write",
		"billing_grant:write", "billing_quota:read", "billing_redeem:read", "billing_redeem:write",
		"billing_issue:read", "billing_issue:write")
	topup := h.product("admin_acceptance_topup", billing.Grant{Type: billing.GrantQuota, Key: "credits", Amount: 1000, Kind: billing.BucketTopup})
	user := h.user()
	order := h.paidOrder(user, topup, 1000)
	if code, body := h.call(http.MethodGet, "/admin/v1/billing/orders/"+order.ID, operator, ""); code != http.StatusOK || len(body["buckets"].([]any)) != 1 {
		t.Fatalf("后台订单详情 = %d %v", code, body)
	}

	refund := func(amount int, key string) string {
		t.Helper()
		h.pay.RefundState("SUCCESS")
		code, body := h.call(http.MethodPost, "/admin/v1/billing/orders/"+order.ID+"/refunds", operator,
			fmt.Sprintf(`{"amount_cents":%d,"reason":"用户申请","note":"内部核对"}`, amount), "Idempotency-Key", key)
		if code != http.StatusOK {
			t.Fatalf("发起退款 = %d %v", code, body)
		}
		id := body["id"].(string)
		h.wait("退款成功", func() (bool, error) {
			detail, err := svc.RefundDetail(h.ctx, id)
			if err != nil {
				return false, err
			}
			if detail.Refund.Status == billing.RefundFailed || detail.Refund.Status == billing.RefundAbnormal {
				return false, fmt.Errorf("退款状态 %s：%s", detail.Refund.Status, detail.Refund.Failure)
			}
			return detail.Refund.Status == billing.RefundSucceeded, nil
		})
		return id
	}
	if code, body := h.call(http.MethodPost, "/admin/v1/billing/orders/"+order.ID+"/refunds", reader,
		`{"amount_cents":400,"reason":"越权"}`, "Idempotency-Key", "reader-refund"); code != http.StatusForbidden || body["code"] != "permission_denied" {
		t.Fatalf("只有订单只读权限不能退款 = %d %v", code, body)
	}
	firstRefund := refund(400, "partial-refund")
	secondRefund := refund(600, "full-refund")
	for i, id := range []string{firstRefund, secondRefund} {
		code, body := h.call(http.MethodGet, "/admin/v1/billing/refunds/"+id, operator, "")
		if code != http.StatusOK || len(body["reclaim_logs"].([]any)) != 1 {
			t.Fatalf("第 %d 笔退款各有独立收回记录 = %d %v", i+1, code, body)
		}
	}

	month := &billing.Product{Code: "admin_acceptance_month", Kind: billing.ProductNonRenewing, Title: "月卡", Period: "P1M",
		Status: billing.ProductActive, Grants: []billing.Grant{{Type: billing.GrantTier, Group: "plan", Level: 2}}}
	if err := svc.CreateProduct(h.ctx, month); err != nil {
		t.Fatal(err)
	}
	code, award := h.call(http.MethodPost, "/admin/v1/billing/awards", operator,
		fmt.Sprintf(`{"user_id":%q,"product_id":%q,"source":"admin","reason":"补偿"}`, user, month.ID), "Idempotency-Key", "acceptance-grant")
	if code != http.StatusOK {
		t.Fatalf("授予 = %d %v", code, award)
	}
	h.wait("授予权益事件", func() (bool, error) {
		_, level, _ := h.listener.snapshot(user + "|tier|plan")
		return level == 2, nil
	})
	if code, body := h.call(http.MethodPost, "/admin/v1/billing/awards/"+award["id"].(string)+"/revoke", operator, `{"reason":"误发"}`); code != http.StatusNoContent {
		t.Fatalf("收回授予 = %d %v", code, body)
	}
	h.wait("收回权益事件", func() (bool, error) {
		_, level, _ := h.listener.snapshot(user + "|tier|plan")
		return level == 0, nil
	})

	code, batch := h.call(http.MethodPost, "/admin/v1/billing/redeem-batches", operator,
		fmt.Sprintf(`{"name":"验收活动","purpose":"campaign","product_id":%q,"code_count":1,"once_per_user":false}`, month.ID),
		"Idempotency-Key", "acceptance-batch")
	if code != http.StatusOK {
		t.Fatalf("新建批次 = %d %v", code, batch)
	}
	redeemCode := batch["codes"].([]any)[0].(string)
	batchID := batch["batch"].(map[string]any)["id"].(string)
	if _, err := svc.Redeem(h.ctx, user, redeemCode, billing.ClientContext{Platform: "web"}); err != nil {
		t.Fatal(err)
	}
	if code, body := h.call(http.MethodPost, "/admin/v1/billing/redeem-batches/"+batchID+"/void", operator,
		`{"revoke":true,"reason":"活动终止"}`); code != http.StatusAccepted {
		t.Fatalf("作废并收回 = %d %v", code, body)
	}
	h.wait("批次收回任务完成", func() (bool, error) {
		detail, err := svc.RedeemBatchDetail(h.ctx, batchID)
		return detail != nil && detail.Stats.Redeemed == 1 && detail.Stats.Revoked == 1, err
	})

	closed := h.order(user, topup, 1000)
	if _, err := h.pool.Exec(h.ctx, `UPDATE orders SET status = 'closed', closed_at = now(), updated_at = now() WHERE id = $1`, closed.ID); err != nil {
		t.Fatal(err)
	}
	h.pay.Pay(wechatpaytest.Paid("wxweb", closed.Number(), "closed-paid", closed.AmountCents, time.Now()))
	if code, body := h.call(http.MethodPost, "/admin/v1/billing/orders/"+closed.ID+"/sync", operator, ""); code != http.StatusAccepted {
		t.Fatalf("关单后同步入队 = %d %v", code, body)
	}
	h.wait("关单后支付入账", func() (bool, error) {
		got, err := svc.Order(h.ctx, user, closed.ID)
		return got != nil && got.Status == billing.OrderPaid, err
	})

	mismatch := h.order(user, topup, 1000)
	header, body := wechatpaytest.Notification("mismatch-notification", wechatpaytest.Paid("wxweb", mismatch.Number(), "mismatch-txn", 999, time.Now()))
	if _, err := svc.ReceiveNotification(h.ctx, "wechatpay", billing.RawNotification{Header: header, Body: body}); err != nil {
		t.Fatal(err)
	}
	h.wait("不匹配通知失败", func() (bool, error) { return h.issue(mismatch.ID, billing.IssueOpen) != nil, nil })
	issue := h.issue(mismatch.ID, billing.IssueOpen)
	if code, body := h.call(http.MethodPost, "/admin/v1/billing/issues/"+issue.ID+"/resolve", operator, `{"resolution":"已核对"}`); code != http.StatusNoContent {
		t.Fatalf("处理待处理 = %d %v", code, body)
	}
	if h.issue(mismatch.ID, billing.IssueResolved) == nil {
		t.Fatal("待处理已标记处理")
	}
	if code, body := h.call(http.MethodPost, "/admin/v1/billing/notifications/"+issue.NotificationID+"/retry", operator, ""); code != http.StatusAccepted {
		t.Fatalf("重试通知 = %d %v", code, body)
	}
	h.wait("处理后再次失败重新打开", func() (bool, error) {
		reopened := h.issue(mismatch.ID, billing.IssueOpen)
		return reopened != nil && strings.Contains(reopened.Detail, "\n"), nil
	})
}

func TestBillingSubscriptionPermissions(t *testing.T) {
	h := newBillingAdminHarness(t)
	_, reader := h.staff("subscription-reader", "billing_subscription:read")
	if code, body := h.call(http.MethodGet, "/admin/v1/billing/subscriptions", reader, ""); code != http.StatusOK || body["total"] != float64(0) {
		t.Fatalf("订阅读取权限 = %d %v", code, body)
	}
	id := uuid.NewV7().String()
	if code, _ := h.call(http.MethodPost, "/admin/v1/billing/subscriptions/"+id+"/sync", reader, ""); code != http.StatusForbidden {
		t.Fatalf("读取权限不能同步订阅 = %d, want 403", code)
	}
	_, operator := h.staff("subscription-operator", "billing_order:operate")
	if code, _ := h.call(http.MethodGet, "/admin/v1/billing/subscriptions", operator, ""); code != http.StatusForbidden {
		t.Fatalf("操作权限不能读取订阅 = %d, want 403", code)
	}
	if code, _ := h.call(http.MethodPost, "/admin/v1/billing/subscriptions/"+id+"/sync", operator, ""); code != http.StatusNotFound {
		t.Fatalf("同步不存在的订阅 = %d, want 404", code)
	}
}

// 免费试用的后台链路：只读权限能看不能改；后台建一个没有上架项的月卡并发布，再建试用引用它；用户列出并领取，授予记下试用
// ID，列表的领取人数加一，再领返回 trial_used；基于旧版本保存返回 409。
func TestBillingAdmin_TrialFlow(t *testing.T) {
	h := newBillingAdminHarness(t)
	svc := h.mods.Billing.Service
	_, reader := h.staff("trial-reader", "billing_catalog:read")
	_, writer := h.staff("trial-writer", "billing_catalog:read", "billing_catalog:write")

	code, product := h.call(http.MethodPost, "/admin/v1/billing/products", writer, `{"code":"plan_trial_card","kind":"non_renewing",
		"title":"体验月卡","period":"P1M","status":"active","grants":[{"type":"tier","group":"plan","level":2},
		{"type":"quota","key":"credits","amount":500,"per":"P1M"}]}`)
	if code != http.StatusOK {
		t.Fatalf("新建商品 = %d %v", code, product)
	}
	body := `{"product_id":"` + product["id"].(string) + `","duration":"P3D","conditions":{"rules":[]},"status":"active"}`
	if code, got := h.call(http.MethodPost, "/admin/v1/billing/trials", reader, body); code != http.StatusForbidden || got["code"] != "permission_denied" {
		t.Fatalf("只读权限不能新建试用 = %d %v", code, got)
	}
	code, trial := h.call(http.MethodPost, "/admin/v1/billing/trials", writer, body)
	if code != http.StatusOK || trial["tier_group"] != "plan" {
		t.Fatalf("新建试用 = %d %v", code, trial)
	}
	trialID := trial["id"].(string)

	user := h.user()
	web := billing.ClientContext{Platform: "web"}
	offers, err := svc.AvailableTrials(h.ctx, user, web)
	if err != nil || len(offers) != 1 || offers[0].Product.Code != "plan_trial_card" {
		t.Fatalf("没有上架项的商品作为试用内容能列出：%+v %v", offers, err)
	}
	if _, err := svc.StartTrial(h.ctx, user, "plan", web); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StartTrial(h.ctx, user, "plan", web); err == nil || !strings.Contains(err.Error(), "trial_used") {
		t.Fatalf("再领 = %v", err)
	}
	var sourceRef string
	if err := h.pool.QueryRow(h.ctx, `SELECT source_ref FROM awards WHERE user_id = $1 AND source = 'trial'`, user).Scan(&sourceRef); err != nil || sourceRef != trialID {
		t.Fatalf("授予记下试用 ID：%q %v", sourceRef, err)
	}
	code, list := h.call(http.MethodGet, "/admin/v1/billing/trials", reader, "")
	if items, _ := list["items"].([]any); code != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["claimed_count"] != float64(1) {
		t.Fatalf("只读权限能看列表和领取人数 = %d %v", code, list)
	}

	update := `{"product_id":"` + product["id"].(string) + `","duration":"P1D","conditions":{"rules":[]},"status":"inactive","version":1}`
	if code, got := h.call(http.MethodPatch, "/admin/v1/billing/trials/"+trialID, writer, update); code != http.StatusOK || got["version"] != float64(2) {
		t.Fatalf("停用 = %d %v", code, got)
	}
	if code, got := h.call(http.MethodPatch, "/admin/v1/billing/trials/"+trialID, writer, update); code != http.StatusConflict || got["code"] != "trial_conflict" {
		t.Fatalf("基于旧版本保存 = %d %v", code, got)
	}
	if offers, err := svc.AvailableTrials(h.ctx, h.user(), web); err != nil || len(offers) != 0 {
		t.Fatalf("停用后不再列出：%+v %v", offers, err)
	}
}
