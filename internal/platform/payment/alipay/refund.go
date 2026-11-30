package alipay

import (
	"context"
	"errors"
	"fmt"
)

// ErrRefundRejected 是支付宝明确拒绝了这次退款（超过退款期限、可退金额不足、交易状态不允许等），钱没有退出去，重试也
// 不会成功；原错误（*APIError）仍在错误链上，可以取出子错误码。
var ErrRefundRejected = errors.New("refund rejected")

// ErrBalanceInsufficient 是卖家余额不足（ACQ.SELLER_BALANCE_NOT_ENOUGH）：这次退款没有发生，充值后用原退款请求号、同样
// 的金额重试即可。
var ErrBalanceInsufficient = errors.New("seller balance insufficient")

// refundUnknownSubCodes 是业务失败（code 40004）里结果不确定、要用同一个退款请求号重试或查询的子错误码：系统错误；
// 退款请求号已经成功退过但金额不同（我方同一个请求号金额不变，出现时以查询为准）。
var refundUnknownSubCodes = map[string]bool{
	"ACQ.SYSTEM_ERROR":              true,
	"ACQ.ENTERPRISE_PAY_BIZ_ERROR":  true,
	"ACQ.DISCORDANT_REPEAT_REQUEST": true,
}

// codeBusinessFailed 是开放平台的"业务处理失败"网关码，具体原因在子错误码；其它网关码（服务不可用、授权、参数、权限）
// 说明请求没有被业务判断过。
const codeBusinessFailed = "40004"

// RefundStatusSuccess 是退款查询的 refund_status：退款成功。
const RefundStatusSuccess = "REFUND_SUCCESS"

// RefundApply 是退款参数。
type RefundApply struct {
	OutTradeNo string
	// OutRequestNo 是退款请求号：同一笔交易内唯一，最长 64 位。同一个请求号重复退款只退一次（重试要用同样的金额）。
	OutRequestNo string
	// Cents 是这次退多少，单位分，转成元两位小数；多次退款的累计不能超过订单金额。
	Cents int64
	// Reason 是退款原因，不超过 256 个字符。
	Reason string
}

type refundBiz struct {
	OutTradeNo   string `json:"out_trade_no"`
	OutRequestNo string `json:"out_request_no"`
	RefundAmount string `json:"refund_amount"`
	RefundReason string `json:"refund_reason,omitempty"`
}

// RefundResult 是退款（alipay.trade.refund）的结果。
type RefundResult struct {
	TradeNo    string `json:"trade_no"`
	OutTradeNo string `json:"out_trade_no"`
	// FundChange 是这次调用是否发生了资金变化：Y 表示退款成功；N 或没有时（如同一个请求号重试）要用退款查询确认。
	FundChange string `json:"fund_change"`
	// RefundFee 是这笔交易累计退款的总金额（元），不是这次的。
	RefundFee string `json:"refund_fee"`
	// GmtRefundPay 是退款支付时间（北京时间）。
	GmtRefundPay string `json:"gmt_refund_pay"`
}

// Refunded 报告这次调用是否确认退款成功（fund_change 为 Y）。
func (r *RefundResult) Refunded() bool { return r.FundChange == "Y" }

// Refund 退款。支付宝明确拒绝时返回的错误匹配 ErrRefundRejected，卖家余额不足匹配 ErrBalanceInsufficient；其它错误结果未知，要用同一个退款请求号、同样的金额
// 重试或查询。
func (c *Client) Refund(ctx context.Context, a RefundApply) (*RefundResult, error) {
	b := refundBiz{OutTradeNo: a.OutTradeNo, OutRequestNo: a.OutRequestNo, RefundAmount: FormatAmount(a.Cents), RefundReason: a.Reason}
	var r RefundResult
	if err := c.call(ctx, "alipay.trade.refund", b, &r); err != nil {
		apiErr, ok := errors.AsType[*APIError](err)
		switch {
		case ok && apiErr.SubCode == "ACQ.SELLER_BALANCE_NOT_ENOUGH":
			return nil, fmt.Errorf("%w: %w", ErrBalanceInsufficient, err)
		case ok && apiErr.Code == codeBusinessFailed && !refundUnknownSubCodes[apiErr.SubCode]:
			return nil, fmt.Errorf("%w: %w", ErrRefundRejected, err)
		}
		return nil, err
	}
	return &r, nil
}

// RefundQueryResult 是退款查询（alipay.trade.fastpay.refund.query）的结果。
type RefundQueryResult struct {
	TradeNo      string `json:"trade_no"`
	OutTradeNo   string `json:"out_trade_no"`
	OutRequestNo string `json:"out_request_no"`
	// RefundStatus 是 REFUND_SUCCESS 时退款成功；没有这个字段表示支付宝没有收到这个退款请求或退款没有成功。
	RefundStatus string `json:"refund_status"`
	// RefundAmount 是这个退款请求的金额（元），TotalAmount 是订单金额。
	RefundAmount string `json:"refund_amount"`
	TotalAmount  string `json:"total_amount"`
	// GmtRefundPay 是退款时间（北京时间），要在 query_options 里指定才返回。
	GmtRefundPay string `json:"gmt_refund_pay"`
}

type refundQueryBiz struct {
	OutTradeNo   string   `json:"out_trade_no"`
	OutRequestNo string   `json:"out_request_no"`
	QueryOptions []string `json:"query_options"`
}

// QueryRefund 按商户订单号和退款请求号查询退款，带上退款时间；交易不存在时返回 ErrTradeNotExist。code 为 10000 只表示
// 查询成功，退款是否成功看 RefundStatus。
func (c *Client) QueryRefund(ctx context.Context, outTradeNo, outRequestNo string) (*RefundQueryResult, error) {
	b := refundQueryBiz{OutTradeNo: outTradeNo, OutRequestNo: outRequestNo, QueryOptions: []string{"gmt_refund_pay"}}
	var r RefundQueryResult
	if err := c.call(ctx, "alipay.trade.fastpay.refund.query", b, &r); err != nil {
		return nil, err
	}
	return &r, nil
}
