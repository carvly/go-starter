package domain_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/events"
)

// refundOrder 由员工发起退款，返回 pending 的退款单。
func (e *env) refundOrder(o *domain.Order, amount int64, key string) (*domain.Refund, error) {
	e.t.Helper()
	return e.svc.RefundOrder(e.t.Context(), domain.RefundInput{
		OrderID: o.ID, AmountCents: amount, Reason: "客服退款", StaffID: newUser(), IdempotencyKey: key,
	})
}

// processRefunds 执行入队的全部退款任务（含处理过程中新入队的，如联动退款），返回最后一个错误。
func (e *env) processRefunds() error {
	var last error
	for i := 0; i < len(e.pub.Refunds); i++ {
		if err := e.svc.ProcessRefund(e.t.Context(), e.pub.Refunds[i]); err != nil {
			last = err
		}
	}
	return last
}

func (e *env) refundStatus(id string) *domain.Refund {
	e.t.Helper()
	r, err := e.svc.Refund(e.t.Context(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) issueKinds() []domain.IssueKind {
	var out []domain.IssueKind
	for _, x := range e.store.Issues() {
		out = append(out, x.Kind)
	}
	return out
}

func (e *env) paidOrder(o *domain.Order) *domain.Order {
	e.t.Helper()
	got, err := e.svc.Order(e.t.Context(), o.UserID, o.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

// 员工全额退款：入队后由任务向渠道发起，成功的同一事务里累加已退金额、收回权益。
func TestRefundOrder_FullRefund(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	o := e.buy(user, e.listing(e.product(proMonthCard()), 5800), 1)
	r, err := e.refundOrder(o, 0, "k1")
	if err != nil || r.Status != domain.RefundPending || r.AmountCents != 5800 || !slices.Contains(e.pub.Refunds, r.ID) {
		t.Fatalf("金额为 0 时退全部可退余额，入队：%+v %v", r, err)
	}
	if lvl := e.tier(user, "plan"); lvl != 2 {
		t.Fatalf("渠道确认之前不收回：%d", lvl)
	}
	if err := e.processRefunds(); err != nil {
		t.Fatal(err)
	}
	if got := e.refundStatus(r.ID); got.Status != domain.RefundSucceeded || got.SucceededAt == nil || got.ChannelRefundID == "" {
		t.Fatalf("退款成功：%+v", got)
	}
	if got := e.paidOrder(o); got.RefundedCents != 5800 {
		t.Fatalf("已退金额：%d", got.RefundedCents)
	}
	last := e.pub.Events[len(e.pub.Events)-1]
	if e.tier(user, "plan") != 0 || last.Reason != events.ReasonRefund {
		t.Fatalf("档位收回：%+v", last)
	}
	if err := e.processRefunds(); err != nil || len(e.pay.RefundRequests) != 1 {
		t.Fatalf("已有结果的退款不再向渠道发起：%d %v", len(e.pay.RefundRequests), err)
	}
}

// 防重复退款：同一个 Key 返回同一笔；不同金额用同一个 Key 报错；没有结果的退款预留金额，合计不能超过实付。
func TestRefundOrder_NoDuplicateRefund(t *testing.T) {
	e := newEnv(t)
	o := e.buy(newUser(), e.listing(e.product(openAddon()), 2500), 1)
	first, err := e.refundOrder(o, 1000, "k1")
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.refundOrder(o, 1000, "k1")
	if err != nil || again.ID != first.ID {
		t.Fatalf("重复提交返回同一笔：%+v %v", again, err)
	}
	if _, err := e.refundOrder(o, 999, "k1"); !errors.Is(err, domain.ErrRefundKeyReused) {
		t.Fatalf("同一个 Key 不同金额：%v", err)
	}
	if _, err := e.refundOrder(o, 1501, "k2"); !errors.Is(err, domain.ErrRefundExceedsRefundable) {
		t.Fatalf("pending 的 1000 也占用可退余额：%v", err)
	}
	if _, err := e.refundOrder(o, 1500, "k2"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.refundOrder(o, 0, "k3"); !errors.Is(err, domain.ErrRefundExceedsRefundable) {
		t.Fatalf("已经没有可退余额：%v", err)
	}
	pending := e.order(newUser(), e.listing(e.product(templatesPack()), 1200), 1)
	if _, err := e.refundOrder(pending, 0, "k1"); !errors.Is(err, domain.ErrOrderNotRefundable) {
		t.Fatalf("没支付的订单不能退：%v", err)
	}
}

// 渠道结果未知（超时）：退款保持 pending，重试用同一个退款单号，渠道去重，只退一次、只收回一次。
func TestProcessRefund_UnknownResultRetriesWithSameNumber(t *testing.T) {
	e := newEnv(t)
	user := newUser()
	o := e.buy(user, e.listing(e.product(proMonthCard()), 5800), 1)
	r, err := e.refundOrder(o, 0, "k1")
	if err != nil {
		t.Fatal(err)
	}
	e.pay.RefundErr = errors.New("timeout")
	if err := e.processRefunds(); err == nil || e.refundStatus(r.ID).Status != domain.RefundPending {
		t.Fatalf("结果未知时返回错误交给队列重试：%v", err)
	}
	e.pay.RefundErr = nil
	if err := e.processRefunds(); err != nil {
		t.Fatal(err)
	}
	if err := e.processRefunds(); err != nil {
		t.Fatal(err)
	}
	reqs := e.pay.RefundRequests
	if len(reqs) != 2 || reqs[0].RefundNumber != reqs[1].RefundNumber || reqs[0].RefundNumber != domain.RefundNumber(r.ID) {
		t.Fatalf("重试用同一个退款单号：%+v", reqs)
	}
	if got := e.paidOrder(o); got.RefundedCents != 5800 || e.refundStatus(r.ID).Status != domain.RefundSucceeded {
		t.Fatalf("只退一次：%+v", got)
	}
}

// 渠道受理后处理中：之后的退款通知带着结果对齐；失败的释放预留金额并记待处理；异常的记待处理，之后渠道处理成功时由定时
// 对齐补上。
func TestRefund_ChannelOutcomes(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	user := newUser()
	o := e.buy(user, e.listing(e.product(openAddon()), 2500), 1)

	e.pay.RefundState = domain.ChannelRefundProcessing
	processing, _ := e.refundOrder(o, 500, "processing")
	if err := e.processRefunds(); err != nil || e.refundStatus(processing.ID).Status != domain.RefundPending {
		t.Fatalf("处理中保持 pending：%v", err)
	}
	at := e.clock
	done := domain.ChannelRefund{State: domain.ChannelRefundSucceeded, ChannelRefundID: "rf-x", AmountCents: 500, SucceededAt: &at}
	if _, err := e.svc.ReceiveNotification(ctx, "wechatpay", e.pay.Notify(domain.Notification{
		NotificationID: "rn-1", RefundNumber: domain.RefundNumber(processing.ID), Refund: &done,
	}, true)); err != nil {
		t.Fatal(err)
	}
	if err := e.drain(); err != nil {
		t.Fatal(err)
	}
	if got := e.refundStatus(processing.ID); got.Status != domain.RefundSucceeded || e.paidOrder(o).RefundedCents != 500 {
		t.Fatalf("退款通知对齐结果：%+v", got)
	}

	e.pay.RefundState = domain.ChannelRefundFailed
	failed, _ := e.refundOrder(o, 2000, "failed")
	if err := e.processRefunds(); err != nil || e.refundStatus(failed.ID).Status != domain.RefundFailed {
		t.Fatalf("渠道拒绝：%v", err)
	}
	if !slices.Contains(e.issueKinds(), domain.IssueRefundFailed) {
		t.Fatalf("失败记待处理：%v", e.issueKinds())
	}

	e.pay.RefundState = domain.ChannelRefundAbnormal
	abnormal, err := e.refundOrder(o, 2000, "abnormal")
	if err != nil {
		t.Fatalf("失败的退款释放预留金额：%v", err)
	}
	if err := e.processRefunds(); err != nil || e.refundStatus(abnormal.ID).Status != domain.RefundAbnormal {
		t.Fatalf("异常：%v", err)
	}
	if !slices.Contains(e.issueKinds(), domain.IssueRefundAbnormal) {
		t.Fatalf("异常记待处理：%v", e.issueKinds())
	}
	e.pay.SetRefund(domain.RefundNumber(abnormal.ID), domain.ChannelRefund{State: domain.ChannelRefundSucceeded, ChannelRefundID: "rf-a", AmountCents: 2000, SucceededAt: &at})
	if n, err := e.svc.SyncDueRefunds(ctx); err != nil || n != 0 {
		t.Fatalf("刚变化的不急着查：%d %v", n, err)
	}
	e.advance(6 * time.Minute)
	if n, err := e.svc.SyncDueRefunds(ctx); err != nil || n != 1 {
		t.Fatalf("定时对齐还没有结果的退款：%d %v", n, err)
	}
	if err := e.processRefunds(); err != nil {
		t.Fatal(err)
	}
	if got := e.refundStatus(abnormal.ID); got.Status != domain.RefundSucceeded || e.paidOrder(o).RefundedCents != 2500 {
		t.Fatalf("异常在渠道处理成功后对齐：%+v", got)
	}
	if b := e.balance(user, "credits"); b.Total != 0 {
		t.Fatalf("累计全额，加油包剩余作废：%+v", b)
	}
}

// 入账前重新校验：先下一笔 Pro 不付，买了 Max 再回来付 Pro，Pro 会被盖住：不发放，记待处理，系统发起全额退款。
func TestConfirmPayment_IneligibleIsRefunded(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	user := newUser()
	pro := e.listing(e.product(proMonthCard()), 5800)
	later := e.order(user, pro, 1)
	e.buy(user, e.listing(e.product(maxMonthCard()), 9800), 1)
	if err := e.svc.ConfirmPayment(ctx, "wechatpay", later.ID, e.paidBy(later, "txn-late")); err != nil {
		t.Fatal(err)
	}
	if got := e.paidOrder(later); got.Status != domain.OrderPaid || got.Fulfillment != domain.FulfillmentUndeliverable ||
		e.balance(user, "credits").Total != 20000 {
		t.Fatalf("钱收了，入账，记为不发放，不发放 Pro：%q %+v", got.Fulfillment, e.balance(user, "credits"))
	}
	if kinds := e.issueKinds(); !slices.Equal(kinds, []domain.IssueKind{domain.IssueIneligiblePayment}) {
		t.Fatalf("待处理：%v", kinds)
	}
	if err := e.processRefunds(); err != nil {
		t.Fatal(err)
	}
	rs := e.store.Refunds()
	if len(rs) != 1 || rs[0].Initiator != domain.RefundBySystem || rs[0].AmountCents != 5800 || rs[0].Status != domain.RefundSucceeded {
		t.Fatalf("系统全额退款：%+v", rs)
	}
	if lvl := e.tier(user, "plan"); lvl != 3 {
		t.Fatalf("Max 不受影响：%d", lvl)
	}
}

// 买断商品按权益判断是否已拥有：两笔都付了，第二笔退款；全额退款后不再拥有，可以重新买。
func TestNonConsumable_OwnedByEntitlement(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	user := newUser()
	l := e.listing(e.product(templatesPack()), 1200)
	a, b := e.order(user, l, 1), e.order(user, l, 1)
	for _, o := range []*domain.Order{a, b} {
		if err := e.svc.ConfirmPayment(ctx, "wechatpay", o.ID, e.paidBy(o, "txn-"+o.ID)); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.processRefunds(); err != nil {
		t.Fatal(err)
	}
	if rs := e.store.Refunds(); len(rs) != 1 || rs[0].OrderID != b.ID {
		t.Fatalf("第二笔已拥有，系统退款：%+v", rs)
	}
	if _, err := e.svc.CreateOrder(ctx, user, domain.CreateOrderInput{ListingID: l.ID, IdempotencyKey: newUser(), Client: webClient}); !errors.Is(err, domain.ErrAlreadyOwned) {
		t.Fatalf("已拥有：%v", err)
	}
	if _, err := e.refundOrder(a, 0, "k"); err != nil {
		t.Fatal(err)
	}
	if err := e.processRefunds(); err != nil {
		t.Fatal(err)
	}
	e.buy(user, l, 1)
}

// openAddon 是不要求档位的加油包。
func openAddon() domain.Product {
	p := addon2000()
	p.Code, p.PurchaseRequires = "addon_open", domain.Conditions{}
	return p
}

// 商户余额不足：退款单保持 pending、占用金额，记待处理；补足余额后定时对齐用原单号重试成功，不建第二笔退款。
func TestRefund_BlockedRetriesWithSameNumber(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	user := newUser()
	o := e.buy(user, e.listing(e.product(proMonthCard()), 5800), 1)
	e.pay.RefundState = domain.ChannelRefundBlocked
	r, err := e.refundOrder(o, 0, "k")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.processRefunds(); err != nil {
		t.Fatal(err)
	}
	got := e.refundStatus(r.ID)
	if got.Status != domain.RefundPending || got.Failure == "" || !slices.Contains(e.issueKinds(), domain.IssueRefundBlocked) {
		t.Fatalf("暂时退不了：保持 pending，记待处理：%+v %v", got, e.issueKinds())
	}
	if _, err := e.refundOrder(o, 1, "k2"); !errors.Is(err, domain.ErrRefundExceedsRefundable) {
		t.Fatalf("仍然占用可退余额：%v", err)
	}
	if lvl := e.tier(user, "plan"); lvl != 2 {
		t.Fatalf("没退成，不收回：%d", lvl)
	}
	e.pay.RefundState = ""
	e.advance(6 * time.Minute)
	if n, err := e.svc.SyncDueRefunds(ctx); err != nil || n != 1 {
		t.Fatalf("定时对齐：%d %v", n, err)
	}
	if err := e.processRefunds(); err != nil {
		t.Fatal(err)
	}
	reqs := e.pay.RefundRequests
	if got := e.refundStatus(r.ID); got.Status != domain.RefundSucceeded || got.Failure != "" || len(e.store.Refunds()) != 1 ||
		reqs[len(reqs)-1].RefundNumber != reqs[0].RefundNumber {
		t.Fatalf("补足后用原单号退成：%+v %+v", got, reqs)
	}
	if lvl := e.tier(user, "plan"); lvl != 0 {
		t.Fatalf("退成后收回：%d", lvl)
	}
}
