package alipay

import (
	"fmt"
	"net/url"
)

// Notification 是异步通知（验签通过、商户校验通过后）的字段。
type Notification struct {
	// NotifyID 是通知 ID，同一条通知重试时不变。
	NotifyID    string
	NotifyType  string
	AppID       string
	SellerID    string
	OutTradeNo  string
	TradeNo     string
	TradeStatus string
	// TotalAmount 是订单金额，单位分。
	TotalCents int64
	// GmtPayment 是付款时间，付款成功的通知才有。
	GmtPayment string
	// OutBizNo 是退款后的通知里的退款请求号（out_request_no）；不是退款引起的通知没有。RefundFee 是交易累计退款的
	// 总金额（元），GmtRefund 是退款时间。部分退款后 trade_status 仍是 TRADE_SUCCESS，全额退款后是 TRADE_CLOSED。
	OutBizNo  string
	RefundFee string
	GmtRefund string
}

// IsRefund 报告这条通知是不是退款引起的。
func (n *Notification) IsRefund() bool { return n.OutBizNo != "" }

// ParseNotification 验证异步通知（POST 表单）的签名并解析：去掉 sign、sign_type，其余参数 URL 解码后按字典序拼接，用支付宝
// 公钥验证。app_id 不是本应用、seller_id 不是配置的收款商户时也按验签失败处理（官方要求忽略这类通知）。body 是原始请求体。
func (c *Client) ParseNotification(body []byte) (*Notification, error) {
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, fmt.Errorf("alipay: notification: decode form: %w", err)
	}
	if err := c.verify(signContent(form, "sign", "sign_type"), form.Get("sign")); err != nil {
		return nil, fmt.Errorf("alipay: notification %w", err)
	}
	n := &Notification{
		NotifyID: form.Get("notify_id"), NotifyType: form.Get("notify_type"), AppID: form.Get("app_id"),
		SellerID: form.Get("seller_id"), OutTradeNo: form.Get("out_trade_no"), TradeNo: form.Get("trade_no"),
		TradeStatus: form.Get("trade_status"), GmtPayment: form.Get("gmt_payment"),
		OutBizNo: form.Get("out_biz_no"), RefundFee: form.Get("refund_fee"), GmtRefund: form.Get("gmt_refund"),
	}
	if n.AppID != c.cfg.AppID || n.SellerID != c.cfg.SellerID {
		return nil, fmt.Errorf("alipay: notification %w: app %s seller %s is not ours", ErrSignature, n.AppID, n.SellerID)
	}
	if n.NotifyID == "" {
		return nil, fmt.Errorf("alipay: notification %w: missing notify_id", ErrSignature)
	}
	if n.TotalCents, err = ParseAmount(form.Get("total_amount")); err != nil {
		return nil, fmt.Errorf("alipay: notification %s: %w", n.NotifyID, err)
	}
	return n, nil
}
