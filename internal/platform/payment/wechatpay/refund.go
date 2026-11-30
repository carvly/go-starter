package wechatpay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// 退款状态（status、refund_status）。
const (
	RefundSuccess    = "SUCCESS"
	RefundClosed     = "CLOSED"
	RefundProcessing = "PROCESSING"
	// RefundAbnormal 是退款异常（如原路退回的银行卡已作废或冻结），要在商户平台或用发起异常退款接口处理。
	RefundAbnormal = "ABNORMAL"
)

// ErrRefundRejected 是微信支付明确拒绝了这次退款申请（超过退款期限、订单状态不允许、参数错误等），钱没有退出去，重试
// 也不会成功；原错误（*APIError）仍在错误链上，可以取出错误码和描述。
var ErrRefundRejected = errors.New("refund rejected")

// ErrBalanceInsufficient 是商户的可用余额不足（NOT_ENOUGH）：这次申请没有被受理，充值后用原退款单号重试即可（官方建议）。
var ErrBalanceInsufficient = errors.New("merchant balance insufficient")

// refundRejectedCodes 是申请退款时表示"受理失败、重试也不会成功"的错误码。SYSTEM_ERROR、FREQUENCY_LIMITED、签名和商户号
// 错误不在其中：前两者要用原退款单号重试，后两者是配置问题，退款没有被判断过。
var refundRejectedCodes = map[string]bool{
	"PARAM_ERROR":           true,
	"INVALID_REQUEST":       true,
	"USER_ACCOUNT_ABNORMAL": true,
	"NO_AUTH":               true,
	"RESOURCE_NOT_EXISTS":   true,
}

// RefundApply 是申请退款的参数。
type RefundApply struct {
	OutTradeNo string
	// OutRefundNo 是商户退款单号：商户内唯一，最长 64 位数字、大小写字母和 _-|*@。同一个单号重复申请只退一次。
	OutRefundNo string
	// Reason 出现在用户收到的退款消息里，不超过 80 字节。
	Reason string
	// NotifyURL 是退款结果通知地址，不能带查询参数。
	NotifyURL string
	// Refund 是这次退多少，Total 是原订单金额，单位分，币种只能是人民币。
	Refund int64
	Total  int64
}

type refundAmount struct {
	Refund   int64  `json:"refund"`
	Total    int64  `json:"total"`
	Currency string `json:"currency"`
}

type refundBody struct {
	OutTradeNo  string       `json:"out_trade_no"`
	OutRefundNo string       `json:"out_refund_no"`
	Reason      string       `json:"reason,omitempty"`
	NotifyURL   string       `json:"notify_url,omitempty"`
	Amount      refundAmount `json:"amount"`
}

// Refund 是一笔退款（申请退款、查询退款的应答，退款通知解密后的内容）。申请和查询的应答里状态字段是 status，通知里是
// refund_status，用 State 取。
type Refund struct {
	MchID         string `json:"mchid"`
	OutTradeNo    string `json:"out_trade_no"`
	TransactionID string `json:"transaction_id"`
	OutRefundNo   string `json:"out_refund_no"`
	RefundID      string `json:"refund_id"`
	Status        string `json:"status"`
	RefundStatus  string `json:"refund_status"`
	// SuccessTime 是退款成功时间（RFC3339），只在成功时有。
	SuccessTime string `json:"success_time"`
	// UserReceivedAccount 是退款入账账户，如"招商银行信用卡0403"。
	UserReceivedAccount string `json:"user_received_account"`
	Amount              struct {
		// Refund 是这笔退款的金额，Total 是原订单金额，单位分。
		Refund   int64  `json:"refund"`
		Total    int64  `json:"total"`
		Currency string `json:"currency"`
	} `json:"amount"`
}

// State 是退款状态：应答里的 status，通知里的 refund_status。
func (r *Refund) State() string {
	if r.Status != "" {
		return r.Status
	}
	return r.RefundStatus
}

// SucceededAt 解析退款成功时间。
func (r *Refund) SucceededAt() (time.Time, error) {
	at, err := time.Parse(time.RFC3339, r.SuccessTime)
	if err != nil {
		return time.Time{}, fmt.Errorf("wechatpay: refund success_time %q: %w", r.SuccessTime, err)
	}
	return at, nil
}

// CreateRefund 申请退款。200 只表示受理，结果看应答里的状态、退款通知或查询。微信支付明确拒绝时返回的错误匹配
// ErrRefundRejected，余额不足匹配 ErrBalanceInsufficient；其它错误（含 SYSTEM_ERROR、FREQUENCY_LIMITED、网络错误）结果未知，要用同一个退款单号、同样的参数
// 重试或查询。
func (c *Client) CreateRefund(ctx context.Context, a RefundApply) (*Refund, error) {
	const path = "/v3/refund/domestic/refunds"
	b := refundBody{OutTradeNo: a.OutTradeNo, OutRefundNo: a.OutRefundNo, Reason: a.Reason, NotifyURL: a.NotifyURL,
		Amount: refundAmount{Refund: a.Refund, Total: a.Total, Currency: "CNY"}}
	var r Refund
	if err := c.do(ctx, "refund", path, http.MethodPost, path, nil, b, &r); err != nil {
		if apiErr, ok := errors.AsType[*APIError](err); ok && apiErr.Code == "NOT_ENOUGH" {
			return nil, fmt.Errorf("%w: %w", ErrBalanceInsufficient, err)
		}
		if apiErr, ok := errors.AsType[*APIError](err); ok && refundRejectedCodes[apiErr.Code] {
			return nil, fmt.Errorf("%w: %w", ErrRefundRejected, err)
		}
		return nil, err
	}
	return &r, nil
}

// QueryRefund 按商户退款单号查询退款；微信支付没有这个退款单时返回 ErrResourceNotExists。
func (c *Client) QueryRefund(ctx context.Context, outRefundNo string) (*Refund, error) {
	path := "/v3/refund/domestic/refunds/" + url.PathEscape(outRefundNo)
	var r Refund
	if err := c.do(ctx, "query refund", "/v3/refund/domestic/refunds/{out_refund_no}", http.MethodGet, path, nil, nil, &r); err != nil {
		return nil, err
	}
	return &r, nil
}
