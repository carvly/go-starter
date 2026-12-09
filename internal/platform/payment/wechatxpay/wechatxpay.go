// Package wechatxpay 是微信小程序虚拟支付（道具直购）的协议层：下单签名、查单、通知已发货、推送事件的解析。不认识
// billing 的订单和渠道，只翻译协议。官方说明见
// https://developers.weixin.qq.com/miniprogram/dev/platform-capabilities/business-capabilities/virtual-payment.html。
package wechatxpay

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"app.local/internal/platform/httpclient"
)

const defaultBaseURL = "https://api.weixin.qq.com"

// AccessTokens 取小程序的 access_token（internal/platform/wechat/miniapp）。
type AccessTokens interface {
	AccessToken(ctx context.Context) (string, error)
	// InvalidateAccessToken 是微信说这个 token 已失效（被别处强制刷新、过期）：丢掉缓存，下次重新取。
	InvalidateAccessToken(token string)
}

// tokenInvalid 是微信说 access_token 无效（40001）或已过期（42001）的错误码。
func tokenInvalid(code int) bool { return code == 40001 || code == 42001 }

// Config 是虚拟支付的配置。一个部署只用一个环境：Sandbox 决定 env 和 AppKey 是哪个环境的。
type Config struct {
	OfferID string
	// AppKey 是小程序后台「虚拟支付 - 基础配置」里与 Sandbox 对应环境的 AppKey。
	AppKey  string
	Sandbox bool
	// BaseURL 为空时用微信的正式地址，测试换成假服务器。
	BaseURL string
	Metrics *httpclient.Metrics
}

// Env 是协议里的 env：0 现网，1 沙箱。
func (c Config) Env() int {
	if c.Sandbox {
		return 1
	}
	return 0
}

// Client 是虚拟支付的服务端客户端。
type Client struct {
	cfg    Config
	tokens AccessTokens
	http   *httpclient.Client
}

// New 校验配置并构造客户端。
func New(cfg Config, tokens AccessTokens) (*Client, error) {
	if cfg.OfferID == "" || cfg.AppKey == "" {
		return nil, errors.New("wechatxpay: offer id and app key are required")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultBaseURL
	}
	h, err := httpclient.New(httpclient.Config{Service: "wechatxpay", BaseURL: cfg.BaseURL, Timeout: 2 * time.Second, Metrics: cfg.Metrics})
	if err != nil {
		return nil, err
	}
	return &Client{cfg: cfg, tokens: tokens, http: h}, nil
}

// Sandbox 报告这个客户端用的是不是沙箱环境。
func (c *Client) Sandbox() bool { return c.cfg.Sandbox }

func hmacHex(key string, data []byte) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write(data)
	return hex.EncodeToString(m.Sum(nil))
}

// PaySig 是支付签名：hex(hmac_sha256(appKey, uri + "&" + body))。客户端调起时 uri 固定 requestVirtualPayment、body 是
// signData；服务端接口的 uri 是请求路径、body 是请求体。
func PaySig(appKey, uri string, body []byte) string {
	return hmacHex(appKey, append([]byte(uri+"&"), body...))
}

// UserSignature 是用户态签名：hex(hmac_sha256(session_key, signData))。
func UserSignature(sessionKey string, signData []byte) string { return hmacHex(sessionKey, signData) }

// Purchase 是一次道具直购的下单参数，金额都是分。
type Purchase struct {
	ProductID string
	Quantity  int64
	// GoodsPrice 是道具单价，必须等于小程序后台配置的价格（否则客户端报 -15013）。
	GoodsPrice int64
	// SellingPrice 是优惠后的实际单价；不低于 GoodsPrice 时不传。
	SellingPrice int64
	OutTradeNo   string
	Attach       string
}

// signData 是 wx.requestVirtualPayment 的 signData，字段名来自官方文档。
type signData struct {
	OfferID              string `json:"offerId"`
	BuyQuantity          int64  `json:"buyQuantity"`
	Env                  int    `json:"env"`
	CurrencyType         string `json:"currencyType"`
	ProductID            string `json:"productId"`
	GoodsPrice           int64  `json:"goodsPrice"`
	ActivitySellingPrice int64  `json:"activitySellingPrice,omitempty"`
	OutTradeNo           string `json:"outTradeNo"`
	Attach               string `json:"attach"`
}

// Invocation 是客户端原样传给 wx.requestVirtualPayment 的参数（mode 固定道具直购）。
type Invocation struct {
	Mode      string `json:"mode"`
	SignData  string `json:"signData"`
	PaySig    string `json:"paySig"`
	Signature string `json:"signature"`
}

// Invoke 生成调起参数：signData 序列化一次，两个签名都签这同一串，客户端原样传，不能重新序列化。
func (c *Client) Invoke(p Purchase, sessionKey string) (Invocation, error) {
	if sessionKey == "" {
		return Invocation{}, errors.New("wechatxpay: session key is required for the user signature")
	}
	d := signData{OfferID: c.cfg.OfferID, BuyQuantity: p.Quantity, Env: c.cfg.Env(), CurrencyType: "CNY", ProductID: p.ProductID,
		GoodsPrice: p.GoodsPrice, OutTradeNo: p.OutTradeNo, Attach: p.Attach}
	if p.SellingPrice > 0 && p.SellingPrice < p.GoodsPrice {
		d.ActivitySellingPrice = p.SellingPrice
	}
	data, err := json.Marshal(d)
	if err != nil {
		return Invocation{}, err
	}
	return Invocation{Mode: "short_series_goods", SignData: string(data), PaySig: PaySig(c.cfg.AppKey, "requestVirtualPayment", data),
		Signature: UserSignature(sessionKey, data)}, nil
}

// 订单状态（query_order 的 order.status）。
const (
	StatusInit           = 0
	StatusCreated        = 1
	StatusPaid           = 2 // 已支付，待发货
	StatusProviding      = 3
	StatusProvided       = 4
	StatusRefundDebited  = 5 // 退款：商户侧扣款完成
	StatusClosed         = 6
	StatusRefundFailed   = 7
	StatusRefundReceived = 8  // 退款：用户侧收款完成
	StatusAdFundRecycled = 9  // 回收广告金完成
	StatusSplitReverted  = 10 // 分账回退完成
)

// OrderTypeIOS 是 Apple 支付的订单（order.order_type）。
const OrderTypeIOS = 7

// Order 是 query_order 返回的订单。
type Order struct {
	OrderID   string `json:"order_id"`
	Status    int    `json:"status"`
	OrderType int    `json:"order_type"`
	OrderFee  int64  `json:"order_fee"`
	PaidFee   int64  `json:"paid_fee"`
	PaidTime  int64  `json:"paid_time"`
	WxOrderID string `json:"wx_order_id"`
	EnvType   int    `json:"env_type"`
}

// Paid 报告订单是否支付过（含之后发货、退款、回收广告金、分账回退的）。
func (o *Order) Paid() bool {
	switch o.Status {
	case StatusPaid, StatusProviding, StatusProvided, StatusRefundDebited, StatusRefundFailed, StatusRefundReceived,
		StatusAdFundRecycled, StatusSplitReverted:
		return true
	}
	return false
}

// Unpaid 报告订单是否还没支付（初始化、已创建）。Paid、Unpaid 和 StatusClosed 之外的状态是官方没列出的，调用方按错误处理。
func (o *Order) Unpaid() bool { return o.Status == StatusInit || o.Status == StatusCreated }

// APIError 是 errcode≠0 的返回。
type APIError struct {
	Code int
	Msg  string
}

func (e *APIError) Error() string { return fmt.Sprintf("errcode %d: %s", e.Code, e.Msg) }

// post 调一个服务端接口：查询串带 access_token，withSig 时再带 pay_sig（按请求路径和请求体签）。
func (c *Client) post(ctx context.Context, path string, body any, withSig bool, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	token, err := c.tokens.AccessToken(ctx)
	if err != nil {
		return fmt.Errorf("wechatxpay: access token: %w", err)
	}
	q := url.Values{"access_token": {token}}
	if withSig {
		q.Set("pay_sig", PaySig(c.cfg.AppKey, path, data))
	}
	return c.http.Do(ctx, httpclient.Request{
		Method: http.MethodPost, Template: path, Path: path, Query: q,
		Header: http.Header{"Content-Type": {"application/json"}}, Body: data,
	}, func(r *httpclient.Response) error {
		if !r.OK() {
			return fmt.Errorf("unexpected status %d", r.Status)
		}
		var e struct {
			ErrCode int    `json:"errcode"`
			ErrMsg  string `json:"errmsg"`
		}
		if err := json.Unmarshal(r.Body, &e); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		if e.ErrCode != 0 {
			if tokenInvalid(e.ErrCode) {
				c.tokens.InvalidateAccessToken(token)
			}
			return &APIError{Code: e.ErrCode, Msg: e.ErrMsg}
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(r.Body, out)
	})
}

// QueryOrder 按我方单号查订单。官方没有列出"订单不存在"的错误码，errcode≠0 一律原样返回（*APIError），不猜。
func (c *Client) QueryOrder(ctx context.Context, openID, orderID string) (*Order, error) {
	var out struct {
		Order Order `json:"order"`
	}
	err := c.post(ctx, "/xpay/query_order", map[string]any{"openid": openID, "env": c.cfg.Env(), "order_id": orderID}, true, &out)
	if err != nil {
		return nil, err
	}
	return &out.Order, nil
}

// NotifyProvideGoods 通知已发货（只要 access_token，不带 pay_sig 和 openid）。
func (c *Client) NotifyProvideGoods(ctx context.Context, orderID string) error {
	return c.post(ctx, "/xpay/notify_provide_goods", map[string]any{"order_id": orderID, "env": c.cfg.Env()}, false, nil)
}
