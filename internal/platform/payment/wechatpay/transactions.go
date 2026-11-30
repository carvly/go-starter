package wechatpay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// 有约定含义的错误码，用 errors.Is 判断（*APIError 实现了 Is）。
var (
	// ErrOrderNotExist 是查单时微信支付没有这笔订单（从没下单成功）：ORDER_NOT_EXIST。
	ErrOrderNotExist = errors.New("wechatpay: order does not exist")
	// ErrOutTradeNoUsed 是商户订单号已经用不同的参数下过单：OUT_TRADE_NO_USED。
	ErrOutTradeNoUsed = errors.New("wechatpay: out_trade_no already used with different parameters")
	// ErrOrderClosed 是订单已关闭，要用新的商户订单号下单：ORDER_CLOSED。
	ErrOrderClosed = errors.New("wechatpay: order closed")
	// ErrResourceNotExists 是查询的资源不存在：RESOURCE_NOT_EXISTS。查询退款时是微信支付没有这个退款单号。
	ErrResourceNotExists = errors.New("wechatpay: resource does not exist")
)

var codeErrors = map[string]error{
	"ORDER_NOT_EXIST":     ErrOrderNotExist,
	"OUT_TRADE_NO_USED":   ErrOutTradeNoUsed,
	"ORDER_CLOSED":        ErrOrderClosed,
	"RESOURCE_NOT_EXISTS": ErrResourceNotExists,
}

// 交易状态（trade_state）。
const (
	TradeStateSuccess = "SUCCESS"
	// TradeStateRefund 是转入退款：订单支付过。
	TradeStateRefund = "REFUND"
	TradeStateNotPay = "NOTPAY"
	TradeStateClosed = "CLOSED"
)

// Prepay 是下单参数，四种下单方式共用；OpenID 只用于 JSAPI，ClientIP 只用于 H5。
type Prepay struct {
	AppID string
	// Description 显示在用户账单里，不超过 127 字节。
	Description string
	// OutTradeNo 是商户订单号：6–32 位数字、大小写字母和 _-|*。
	OutTradeNo string
	// TimeExpire 是支付截止时间：不早于下单后 1 分钟，Native 不晚于 7 天，其它不晚于 15 天。
	TimeExpire time.Time
	NotifyURL  string
	// Total 是金额，单位分，币种只能是人民币。
	Total    int64
	OpenID   string
	ClientIP string
}

type prepayAmount struct {
	Total    int64  `json:"total"`
	Currency string `json:"currency"`
}

type prepayPayer struct {
	OpenID string `json:"openid"`
}

type prepaySceneInfo struct {
	PayerClientIP string `json:"payer_client_ip"`
	H5Info        struct {
		Type string `json:"type"`
	} `json:"h5_info"`
}

type prepayBody struct {
	AppID       string           `json:"appid"`
	MchID       string           `json:"mchid"`
	Description string           `json:"description"`
	OutTradeNo  string           `json:"out_trade_no"`
	TimeExpire  string           `json:"time_expire,omitempty"`
	NotifyURL   string           `json:"notify_url"`
	Amount      prepayAmount     `json:"amount"`
	Payer       *prepayPayer     `json:"payer,omitempty"`
	SceneInfo   *prepaySceneInfo `json:"scene_info,omitempty"`
}

// prepayResult 是四种下单的应答，各自只有其中一个字段。
type prepayResult struct {
	PrepayID string `json:"prepay_id"`
	CodeURL  string `json:"code_url"`
	H5URL    string `json:"h5_url"`
}

// prepay 是四种下单的共同部分：kind 是 jsapi、app、native、h5。
func (c *Client) prepay(ctx context.Context, kind string, p Prepay) (prepayResult, error) {
	b := prepayBody{
		AppID: p.AppID, MchID: c.cfg.MchID, Description: p.Description, OutTradeNo: p.OutTradeNo, NotifyURL: p.NotifyURL,
		Amount: prepayAmount{Total: p.Total, Currency: "CNY"},
	}
	if !p.TimeExpire.IsZero() {
		b.TimeExpire = p.TimeExpire.Truncate(time.Second).Format(time.RFC3339)
	}
	switch kind {
	case "jsapi":
		b.Payer = &prepayPayer{OpenID: p.OpenID}
	case "h5":
		b.SceneInfo = &prepaySceneInfo{PayerClientIP: p.ClientIP}
		b.SceneInfo.H5Info.Type = "Wap"
	}
	path := "/v3/pay/transactions/" + kind
	var out prepayResult
	err := c.do(ctx, "prepay "+kind, path, http.MethodPost, path, nil, b, &out)
	return out, err
}

// PrepayJSAPI 是 JSAPI 下单（微信内打开的网页），返回 prepay_id（2 小时有效）。
func (c *Client) PrepayJSAPI(ctx context.Context, p Prepay) (string, error) {
	r, err := c.prepay(ctx, "jsapi", p)
	return r.PrepayID, err
}

// PrepayApp 是 App 下单，返回 prepay_id（2 小时有效）。
func (c *Client) PrepayApp(ctx context.Context, p Prepay) (string, error) {
	r, err := c.prepay(ctx, "app", p)
	return r.PrepayID, err
}

// PrepayNative 是 Native 下单（电脑网页扫码），返回生成二维码用的 code_url。
func (c *Client) PrepayNative(ctx context.Context, p Prepay) (string, error) {
	r, err := c.prepay(ctx, "native", p)
	return r.CodeURL, err
}

// PrepayH5 是 H5 下单（手机浏览器），返回拉起微信的 h5_url（5 分钟有效，只能追加 redirect_url 参数）。
func (c *Client) PrepayH5(ctx context.Context, p Prepay) (string, error) {
	r, err := c.prepay(ctx, "h5", p)
	return r.H5URL, err
}

// Transaction 是一笔交易（查单应答、支付通知解密后的内容）。
type Transaction struct {
	AppID          string `json:"appid"`
	MchID          string `json:"mchid"`
	OutTradeNo     string `json:"out_trade_no"`
	TransactionID  string `json:"transaction_id"`
	TradeType      string `json:"trade_type"`
	TradeState     string `json:"trade_state"`
	TradeStateDesc string `json:"trade_state_desc"`
	// SuccessTime 是支付完成时间（RFC3339），只在支付过的交易上有。
	SuccessTime string `json:"success_time"`
	Payer       struct {
		OpenID string `json:"openid"`
	} `json:"payer"`
	Amount struct {
		// Total 是订单金额，PayerTotal 是用户实付（扣除代金券），单位分。
		Total         int64  `json:"total"`
		PayerTotal    int64  `json:"payer_total"`
		Currency      string `json:"currency"`
		PayerCurrency string `json:"payer_currency"`
	} `json:"amount"`
}

// Paid 报告交易是否支付过：SUCCESS，或已经转入退款的 REFUND。
func (t *Transaction) Paid() bool {
	return t.TradeState == TradeStateSuccess || t.TradeState == TradeStateRefund
}

// PaidAt 解析支付完成时间。
func (t *Transaction) PaidAt() (time.Time, error) {
	at, err := time.Parse(time.RFC3339, t.SuccessTime)
	if err != nil {
		return time.Time{}, fmt.Errorf("wechatpay: success_time %q: %w", t.SuccessTime, err)
	}
	return at, nil
}

// QueryByOutTradeNo 按商户订单号查单；微信支付没有这笔订单时返回 ErrOrderNotExist。
func (c *Client) QueryByOutTradeNo(ctx context.Context, outTradeNo string) (*Transaction, error) {
	path := "/v3/pay/transactions/out-trade-no/" + url.PathEscape(outTradeNo)
	var t Transaction
	if err := c.do(ctx, "query", "/v3/pay/transactions/out-trade-no/{out_trade_no}", http.MethodGet, path,
		url.Values{"mchid": {c.cfg.MchID}}, nil, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// Close 关单：只用于未支付的订单，关单后不能再支付。
func (c *Client) Close(ctx context.Context, outTradeNo string) error {
	path := "/v3/pay/transactions/out-trade-no/" + url.PathEscape(outTradeNo) + "/close"
	return c.do(ctx, "close", "/v3/pay/transactions/out-trade-no/{out_trade_no}/close", http.MethodPost, path, nil,
		map[string]string{"mchid": c.cfg.MchID}, nil)
}
