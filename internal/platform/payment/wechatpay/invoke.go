package wechatpay

import "strconv"

// NativeParams 是 Native 下单给客户端的参数：用 code_url 生成二维码。
type NativeParams struct {
	CodeURL string `json:"code_url"`
}

// H5Params 是 H5 下单给客户端的参数：打开 h5_url 拉起微信（只能追加 redirect_url 参数）。
type H5Params struct {
	H5URL string `json:"h5_url"`
}

// JSAPIParams 是微信内网页（WeixinJSBridge）或小程序 wx.requestPayment 调起支付的参数。appId 只参与签名、小程序不传，
// 网页的 WeixinJSBridge 要传。
type JSAPIParams struct {
	AppID     string `json:"appId"`
	TimeStamp string `json:"timeStamp"`
	NonceStr  string `json:"nonceStr"`
	Package   string `json:"package"`
	SignType  string `json:"signType"`
	PaySign   string `json:"paySign"`
}

// JSAPIParams 给 JSAPI 下单返回的 prepay_id 签名：签名串是 appId、时间戳、随机串、package 四行，appId 必须是下单时的。
func (c *Client) JSAPIParams(appID, prepayID string) (JSAPIParams, error) {
	p := JSAPIParams{
		AppID: appID, TimeStamp: strconv.FormatInt(c.cfg.Now().Unix(), 10), NonceStr: nonce(),
		Package: "prepay_id=" + prepayID, SignType: "RSA",
	}
	sig, err := c.sign(p.AppID, p.TimeStamp, p.NonceStr, p.Package)
	if err != nil {
		return JSAPIParams{}, err
	}
	p.PaySign = sig
	return p, nil
}

// AppParams 是 App 调起支付（OpenSDK 的 PayReq）的参数，字段名按 Android SDK；iOS 的 package 字段同名。
type AppParams struct {
	AppID     string `json:"appid"`
	PartnerID string `json:"partnerid"`
	PrepayID  string `json:"prepayid"`
	Package   string `json:"package"`
	NonceStr  string `json:"noncestr"`
	TimeStamp string `json:"timestamp"`
	Sign      string `json:"sign"`
}

// AppParams 给 App 下单返回的 prepay_id 签名：签名串是 appId、时间戳、随机串、prepay_id 四行，partnerid 和 package
// 不参与签名。
func (c *Client) AppParams(appID, prepayID string) (AppParams, error) {
	p := AppParams{
		AppID: appID, PartnerID: c.cfg.MchID, PrepayID: prepayID, Package: "Sign=WXPay",
		NonceStr: nonce(), TimeStamp: strconv.FormatInt(c.cfg.Now().Unix(), 10),
	}
	sig, err := c.sign(p.AppID, p.TimeStamp, p.NonceStr, p.PrepayID)
	if err != nil {
		return AppParams{}, err
	}
	p.Sign = sig
	return p, nil
}
