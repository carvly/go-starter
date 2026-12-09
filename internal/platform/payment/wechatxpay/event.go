package wechatxpay

import (
	"encoding/json"
	"fmt"
)

// 推送的事件类型（解密后明文的 Event）。
const (
	EventGoodsDeliver     = "xpay_goods_deliver_notify"
	EventRefund           = "xpay_refund_notify"
	EventIOSRefundInquiry = "xpay_subscribe_ios_refund_query_notify"
)

// Event 是解密后的推送明文，字段名来自官方文档：发货、退款推送是大驼峰，iOS 退款问询是下划线。
type Event struct {
	Event string `json:"Event"`
	// 发货推送。
	OpenID     string `json:"OpenId"`
	OutTradeNo string `json:"OutTradeNo"`
	Env        int    `json:"Env"`
	// 退款推送：MchOrderId 是我方订单号；MchRefundId 是商户退款单号（我方发起时是我方退款单号）。
	WxRefundID          string `json:"WxRefundId"`
	MchRefundID         string `json:"MchRefundId"`
	MchOrderID          string `json:"MchOrderId"`
	RefundFee           int64  `json:"RefundFee"`
	RetCode             int    `json:"RetCode"`
	RetMsg              string `json:"RetMsg"`
	RefundSuccTimestamp int64  `json:"RefundSuccTimestamp"`
	// iOS 退款问询。
	PayOrderID    string `json:"pay_order_id"`
	ProvideStatus string `json:"provide_status"`
}

// ParseEvent 解析解密后的推送明文。
func ParseEvent(plain []byte) (Event, error) {
	var e Event
	if err := json.Unmarshal(plain, &e); err != nil {
		return Event{}, fmt.Errorf("wechatxpay: decode event: %w", err)
	}
	return e, nil
}

// IOSRefundAnswer 是 iOS 退款问询的应答明文：ResultCode 0 建议退款、1 拒绝；Evidence 是决策依据（必填）。
type IOSRefundAnswer struct {
	ResultCode int    `json:"result_code"`
	ResultInfo string `json:"result_info"`
	Evidence   string `json:"evidence"`
}
