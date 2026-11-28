package alipay

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// 交易状态（trade_status）。
const (
	TradeWaitBuyerPay = "WAIT_BUYER_PAY"
	TradeSuccess      = "TRADE_SUCCESS"
	// TradeFinished 是不可退款的成功：支持退款的产品在退款期过后进入，不支持退款的产品付款即是。
	TradeFinished = "TRADE_FINISHED"
	// TradeClosed 是未付款超时关闭、主动关闭，或全额退款后。
	TradeClosed = "TRADE_CLOSED"
)

// Pay 是支付参数，三种支付共用。
type Pay struct {
	OutTradeNo string
	// TotalCents 是金额，单位分，转成元两位小数；只收人民币。
	TotalCents int64
	// Subject 是订单标题，不超过 256 字符，不能含 / = & 等特殊字符。
	Subject string
	// TimeExpire 是支付截止时间：电脑网站、手机网站支付在 1 分钟到 15 天之间，App 支付在 5 分钟到 15 天之间。
	TimeExpire time.Time
	NotifyURL  string
	// ReturnURL 是电脑网站、手机网站支付完成后跳回的页面；App 支付不用。
	ReturnURL string
	// QuitURL 是手机网站支付中途退出时跳回的页面。
	QuitURL string
}

type payBiz struct {
	OutTradeNo  string `json:"out_trade_no"`
	TotalAmount string `json:"total_amount"`
	Subject     string `json:"subject"`
	ProductCode string `json:"product_code"`
	TimeExpire  string `json:"time_expire,omitempty"`
	QuitURL     string `json:"quit_url,omitempty"`
}

func (p Pay) biz(productCode string) payBiz {
	b := payBiz{OutTradeNo: p.OutTradeNo, TotalAmount: FormatAmount(p.TotalCents), Subject: p.Subject, ProductCode: productCode}
	if !p.TimeExpire.IsZero() {
		b.TimeExpire = p.TimeExpire.In(shanghai).Format(timeLayout)
	}
	return b
}

// PagePayURL 是电脑网站支付（alipay.trade.page.pay）的跳转地址：浏览器打开它进入支付宝收银台。只在本地签名，不请求支付宝；
// 同一个 out_trade_no、同样的参数可以重新生成（时间戳和签名会变）。
func (c *Client) PagePayURL(p Pay) (string, error) {
	params, err := c.signedParams("alipay.trade.page.pay", p.biz("FAST_INSTANT_TRADE_PAY"), p.NotifyURL, p.ReturnURL)
	if err != nil {
		return "", err
	}
	return c.cfg.Gateway + "?" + params.Encode(), nil
}

// WapPayURL 是手机网站支付（alipay.trade.wap.pay）的跳转地址，规则同 PagePayURL。
func (c *Client) WapPayURL(p Pay) (string, error) {
	b := p.biz("QUICK_WAP_WAY")
	b.QuitURL = p.QuitURL
	params, err := c.signedParams("alipay.trade.wap.pay", b, p.NotifyURL, p.ReturnURL)
	if err != nil {
		return "", err
	}
	return c.cfg.Gateway + "?" + params.Encode(), nil
}

// AppOrderString 是 App 支付（alipay.trade.app.pay）给客户端 SDK 的 orderStr：URL 编码后的全部参数（含 sign）。只在本地
// 签名；支付宝在用户输入支付密码后才创建交易。
func (c *Client) AppOrderString(p Pay) (string, error) {
	params, err := c.signedParams("alipay.trade.app.pay", p.biz("QUICK_MSECURITY_PAY"), p.NotifyURL, "")
	if err != nil {
		return "", err
	}
	return params.Encode(), nil
}

// Trade 是查单结果。
type Trade struct {
	TradeNo     string `json:"trade_no"`
	OutTradeNo  string `json:"out_trade_no"`
	TradeStatus string `json:"trade_status"`
	TotalAmount string `json:"total_amount"`
	// SendPayDate 是本次交易打款给卖家的时间（北京时间）。
	SendPayDate string `json:"send_pay_date"`
}

// Paid 报告交易是否付款成功：TRADE_SUCCESS 或 TRADE_FINISHED。
func Paid(status string) bool { return status == TradeSuccess || status == TradeFinished }

// Query 按商户订单号查单；交易不存在（还没创单）时返回 ErrTradeNotExist。
func (c *Client) Query(ctx context.Context, outTradeNo string) (*Trade, error) {
	var t Trade
	if err := c.call(ctx, "alipay.trade.query", map[string]string{"out_trade_no": outTradeNo}, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// Close 关闭等待付款的交易，关闭后不能再付；交易不存在时返回 ErrTradeNotExist。
func (c *Client) Close(ctx context.Context, outTradeNo string) error {
	return c.call(ctx, "alipay.trade.close", map[string]string{"out_trade_no": outTradeNo}, nil)
}

// FormatAmount 把分写成元，两位小数。
func FormatAmount(cents int64) string {
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}

// ParseAmount 把元（最多两位小数）解析成分。
func ParseAmount(s string) (int64, error) {
	yuan, frac, _ := strings.Cut(s, ".")
	if yuan == "" || len(frac) > 2 {
		return 0, fmt.Errorf("alipay: amount %q", s)
	}
	frac += strings.Repeat("0", 2-len(frac))
	y, err1 := strconv.ParseInt(yuan, 10, 64)
	f, err2 := strconv.ParseInt(frac, 10, 64)
	if err1 != nil || err2 != nil || y < 0 || y > 1<<40 {
		return 0, fmt.Errorf("alipay: amount %q", s)
	}
	return y*100 + f, nil
}

// ParseTime 解析支付宝的时间（北京时间 yyyy-MM-dd HH:mm:ss）。
func ParseTime(s string) (time.Time, error) {
	t, err := time.ParseInLocation(timeLayout, s, shanghai)
	if err != nil {
		return time.Time{}, fmt.Errorf("alipay: time %q: %w", s, err)
	}
	return t, nil
}
