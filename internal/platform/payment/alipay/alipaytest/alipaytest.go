// Package alipaytest 是假的支付宝网关：校验请求签名、按商户订单号记录交易和它的退款、给同步响应签名，并能构造验签能通过的
// 异步通知（付款和退款后的）。
// 供渠道适配层和组合根的测试使用。
package alipaytest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"app.local/internal/platform/payment/alipay"
)

const (
	AppID    = "2021000000000001"
	SellerID = "2088000000000001"
)

var (
	keysOnce      sync.Once
	appKey, apKey *rsa.PrivateKey
)

// keys 是应用密钥对和支付宝密钥对（假网关用支付宝私钥给响应和通知签名）。
func keys() (*rsa.PrivateKey, *rsa.PrivateKey) {
	keysOnce.Do(func() {
		var err error
		if appKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
		if apKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
	})
	return appKey, apKey
}

// PrivateKey 是配置用的应用私钥（base64 的 PKCS#8 DER）；PublicKey 是配置用的支付宝公钥（base64 的 PKIX DER）。
func PrivateKey() string {
	a, _ := keys()
	der, err := x509.MarshalPKCS8PrivateKey(a)
	if err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

func PublicKey() string {
	_, p := keys()
	der, err := x509.MarshalPKIXPublicKey(&p.PublicKey)
	if err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

func content(params url.Values, exclude ...string) string {
	var keys []string
	for k := range params {
		if strings.TrimSpace(params.Get(k)) != "" && !slices.Contains(exclude, k) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + params.Get(k)
	}
	return strings.Join(parts, "&")
}

func sign(key *rsa.PrivateKey, s string) string {
	sum := sha256.Sum256([]byte(s))
	sig, err := rsa.SignPKCS1v15(nil, key, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(sig)
}

// VerifyParams 按开放平台的规则校验一组请求参数（支付串、跳转地址的查询串，或服务端调用的全部参数）的签名：除 sign 外都
// 参与，包括 sign_type。
func VerifyParams(params url.Values) bool {
	a, _ := keys()
	raw, err := base64.StdEncoding.DecodeString(params.Get("sign"))
	if err != nil {
		return false
	}
	sum := sha256.Sum256([]byte(content(params, "sign")))
	return params.Get("app_id") == AppID && params.Get("sign_type") == "RSA2" &&
		rsa.VerifyPKCS1v15(&a.PublicKey, crypto.SHA256, sum[:], raw) == nil
}

// trade 是假网关里的一笔交易；refunds 是成功的退款，按退款请求号。
type trade struct {
	status, tradeNo, amount, payDate string
	refunds                          map[string]refund
}

type refund struct {
	cents int64
	at    string
}

// Server 是假的支付宝网关。
type Server struct {
	URL    string
	mu     sync.Mutex
	trades map[string]*trade
	// rejectRefund 不为空时退款返回这个子错误码（code 40004）。
	rejectRefund string
	Requests     []url.Values
}

// RejectRefund 让之后的退款返回业务失败和子错误码 subCode（如 ACQ.SELLER_BALANCE_NOT_ENOUGH、ACQ.SYSTEM_ERROR）；为空时
// 恢复正常。
func (s *Server) RejectRefund(subCode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rejectRefund = subCode
}

// Refunds 是交易上成功的退款数（同一个退款请求号重复退款只算一次）。
func (s *Server) Refunds(outTradeNo string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.trades[outTradeNo]; ok {
		return len(t.refunds)
	}
	return 0
}

// NewServer 启动假网关，测试结束时关闭。URL 就是网关地址（相当于 gateway.do）。
func NewServer(t *testing.T) *Server {
	t.Helper()
	s := &Server{trades: map[string]*trade{}}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	s.URL = ts.URL + "/gateway.do"
	return s
}

// Open 模拟用户打开收银台、输入了密码但还没付完：交易已创建，等待付款。
func (s *Server) Open(outTradeNo string, cents int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trades[outTradeNo] = &trade{status: alipay.TradeWaitBuyerPay, tradeNo: "2026" + outTradeNo, amount: alipay.FormatAmount(cents)}
}

// Pay 模拟用户付款成功。
func (s *Server) Pay(outTradeNo, tradeNo string, cents int64, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trades[outTradeNo] = &trade{status: alipay.TradeSuccess, tradeNo: tradeNo, amount: alipay.FormatAmount(cents),
		payDate: at.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05")}
}

// Status 是交易现在的状态，不存在时为空。
func (s *Server) Status(outTradeNo string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.trades[outTradeNo]; ok {
		return t.status
	}
	return ""
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	params := r.URL.Query()
	form, _ := url.ParseQuery(string(body))
	params.Set("biz_content", form.Get("biz_content"))
	if !VerifyParams(params) {
		reply(w, "error_response", map[string]string{"code": "40002", "msg": "Invalid Arguments", "sub_code": "isv.invalid-signature", "sub_msg": "验签出错"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Requests = append(s.Requests, params)
	var biz struct {
		OutTradeNo   string   `json:"out_trade_no"`
		OutRequestNo string   `json:"out_request_no"`
		RefundAmount string   `json:"refund_amount"`
		QueryOptions []string `json:"query_options"`
	}
	_ = json.Unmarshal([]byte(params.Get("biz_content")), &biz)
	method := params.Get("method")
	node := strings.ReplaceAll(method, ".", "_") + "_response"
	t, ok := s.trades[biz.OutTradeNo]
	if !ok {
		reply(w, node, map[string]string{"code": "40004", "msg": "Business Failed", "sub_code": "ACQ.TRADE_NOT_EXIST", "sub_msg": "交易不存在"})
		return
	}
	switch method {
	case "alipay.trade.query":
		reply(w, node, map[string]string{"code": "10000", "msg": "Success", "out_trade_no": biz.OutTradeNo, "trade_no": t.tradeNo,
			"trade_status": t.status, "total_amount": t.amount, "send_pay_date": t.payDate})
	case "alipay.trade.close":
		if t.status != alipay.TradeWaitBuyerPay {
			reply(w, node, map[string]string{"code": "40004", "msg": "Business Failed", "sub_code": "ACQ.TRADE_STATUS_ERROR", "sub_msg": "交易状态不合法"})
			return
		}
		t.status = alipay.TradeClosed
		reply(w, node, map[string]string{"code": "10000", "msg": "Success", "out_trade_no": biz.OutTradeNo, "trade_no": t.tradeNo})
	case "alipay.trade.refund":
		s.refund(w, node, t, biz.OutRequestNo, biz.RefundAmount)
	case "alipay.trade.fastpay.refund.query":
		result := map[string]string{"code": "10000", "msg": "Success", "out_trade_no": biz.OutTradeNo, "trade_no": t.tradeNo}
		if rf, ok := t.refunds[biz.OutRequestNo]; ok {
			result["out_request_no"], result["refund_status"] = biz.OutRequestNo, alipay.RefundStatusSuccess
			result["refund_amount"], result["total_amount"] = alipay.FormatAmount(rf.cents), t.amount
			if slices.Contains(biz.QueryOptions, "gmt_refund_pay") {
				result["gmt_refund_pay"] = rf.at
			}
		}
		reply(w, node, result)
	default:
		reply(w, "error_response", map[string]string{"code": "40004", "msg": "Business Failed", "sub_code": "isv.invalid-method"})
	}
}

// refund 退款：同一个退款请求号、同样的金额重复退款返回成功但 fund_change 为 N；累计超过订单金额、交易没付款时拒绝。
// 全额退完后交易关闭。
func (s *Server) refund(w http.ResponseWriter, node string, t *trade, outRequestNo, amount string) {
	fail := func(subCode string) {
		reply(w, node, map[string]string{"code": "40004", "msg": "Business Failed", "sub_code": subCode, "sub_msg": "rejected"})
	}
	if s.rejectRefund != "" {
		fail(s.rejectRefund)
		return
	}
	cents, err := alipay.ParseAmount(amount)
	total, _ := alipay.ParseAmount(t.amount)
	result := map[string]string{"code": "10000", "msg": "Success", "trade_no": t.tradeNo, "fund_change": "N"}
	if rf, ok := t.refunds[outRequestNo]; ok {
		if rf.cents != cents {
			fail("ACQ.DISCORDANT_REPEAT_REQUEST")
			return
		}
		result["gmt_refund_pay"] = rf.at
	} else {
		if !alipay.Paid(t.status) {
			fail("ACQ.TRADE_STATUS_ERROR")
			return
		}
		var refunded int64
		for _, rf := range t.refunds {
			refunded += rf.cents
		}
		if err != nil || cents <= 0 || refunded+cents > total {
			fail("ACQ.REFUND_AMT_NOT_EQUAL_TOTAL")
			return
		}
		at := time.Now().In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05")
		if t.refunds == nil {
			t.refunds = map[string]refund{}
		}
		t.refunds[outRequestNo] = refund{cents: cents, at: at}
		if refunded+cents == total {
			t.status = alipay.TradeClosed
		}
		result["fund_change"], result["gmt_refund_pay"] = "Y", at
	}
	var refunded int64
	for _, rf := range t.refunds {
		refunded += rf.cents
	}
	result["refund_fee"] = alipay.FormatAmount(refunded)
	reply(w, node, result)
}

// reply 写同步响应：被签名的是 <node> 的原始 JSON。
func reply(w http.ResponseWriter, node string, result map[string]string) {
	_, ap := keys()
	raw, err := json.Marshal(result)
	if err != nil {
		panic(err)
	}
	sig, err := json.Marshal(sign(ap, string(raw)))
	if err != nil {
		panic(err)
	}
	w.Header().Set("Content-Type", "application/json;charset=utf-8")
	_, _ = w.Write([]byte(`{"` + node + `":` + string(raw) + `,"sign":` + string(sig) + `}`))
}

// Sign 用支付宝私钥给任意内容签名，测试构造特殊的响应用。
func Sign(s string) string {
	_, ap := keys()
	return sign(ap, s)
}

// Paid 是一条付款成功通知的字段。
func Paid(notifyID, outTradeNo, tradeNo string, cents int64, at time.Time) url.Values {
	ts := at.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05")
	return url.Values{
		"notify_id": {notifyID}, "notify_type": {"trade_status_sync"}, "notify_time": {ts}, "charset": {"utf-8"}, "version": {"1.0"},
		"app_id": {AppID}, "auth_app_id": {AppID}, "seller_id": {SellerID}, "out_trade_no": {outTradeNo}, "trade_no": {tradeNo},
		"trade_status": {alipay.TradeSuccess}, "total_amount": {alipay.FormatAmount(cents)}, "receipt_amount": {alipay.FormatAmount(cents)},
		"gmt_create": {ts}, "gmt_payment": {ts}, "subject": {"Pro 会员卡 / 测试"},
	}
}

// Refunded 是一条退款后的通知的字段：带 out_biz_no（退款请求号）、refund_fee（累计退款）、gmt_refund；累计退完时交易
// 状态是 TRADE_CLOSED，否则仍是 TRADE_SUCCESS。
func Refunded(notifyID, outTradeNo, tradeNo, outBizNo string, totalCents, refundedCents int64, at time.Time) url.Values {
	f := Paid(notifyID, outTradeNo, tradeNo, totalCents, at)
	f.Set("out_biz_no", outBizNo)
	f.Set("refund_fee", alipay.FormatAmount(refundedCents))
	f.Set("gmt_refund", at.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05.000"))
	if refundedCents == totalCents {
		f.Set("trade_status", alipay.TradeClosed)
	}
	return f
}

// Notification 给通知字段签名，返回 POST 的表单请求体：去掉 sign、sign_type 后按字典序拼接签名。
func Notification(fields url.Values) []byte {
	_, ap := keys()
	f := url.Values{}
	for k, v := range fields {
		f[k] = slices.Clone(v)
	}
	f.Set("sign_type", "RSA2")
	f.Set("sign", sign(ap, content(f, "sign", "sign_type")))
	return []byte(f.Encode())
}
