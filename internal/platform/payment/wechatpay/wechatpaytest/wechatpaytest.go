// Package wechatpaytest 是假的微信支付：校验请求签名、按商户订单号记录交易、按商户退款单号记录退款、给应答签名，并能
// 构造验签能通过的支付通知和退款通知。
// 供渠道适配层和组合根的测试使用。
package wechatpaytest

import (
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"app.local/internal/platform/payment/wechatpay"
)

const (
	MchID       = "1900009191"
	CertSerial  = "MCH_SERIAL_TEST"
	PublicKeyID = "PUB_KEY_ID_0100000000000000000000000000"
	APIv3Key    = "0123456789abcdef0123456789abcdef"
)

var (
	keysOnce           sync.Once
	merchantKey, wxKey *rsa.PrivateKey
)

func keys() (*rsa.PrivateKey, *rsa.PrivateKey) {
	keysOnce.Do(func() {
		var err error
		if merchantKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
		if wxKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
	})
	return merchantKey, wxKey
}

// PrivateKey、PublicKey 是配置用的 base64 DER：商户 API 私钥和微信支付公钥。
func PrivateKey() string {
	m, _ := keys()
	der, err := x509.MarshalPKCS8PrivateKey(m)
	if err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

func PublicKey() string {
	_, w := keys()
	der, err := x509.MarshalPKIXPublicKey(&w.PublicKey)
	if err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

// MerchantPublicKey 验证调起支付参数的签名用。
func MerchantPublicKey() *rsa.PublicKey {
	m, _ := keys()
	return &m.PublicKey
}

// Request 是收到的一次请求。
type Request struct {
	Method string
	Path   string
	Body   map[string]any
}

// Server 是假的微信支付服务器。
type Server struct {
	URL string
	mu  sync.Mutex
	// paid 是已支付的交易，按商户订单号；closed 是关过的订单号；orders 是下过单的订单号。
	paid   map[string]wechatpay.Transaction
	closed map[string]bool
	orders map[string]bool
	// rejectPrepay 不为空时下单返回这个错误码（403）。
	rejectPrepay string
	// refunds 是受理过的退款，按商户退款单号；refundState 是新受理的退款的状态（默认 PROCESSING）；rejectRefund 不为空时
	// 申请退款返回这个错误码。
	refunds      map[string]wechatpay.Refund
	refundState  string
	rejectRefund string
	Requests     []Request
}

// RejectRefund 让之后的申请退款返回错误码 code（HTTP 状态码按微信支付文档），不受理；code 为空时恢复正常。
func (s *Server) RejectRefund(code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rejectRefund = code
}

// RefundState 设定之后新受理的退款在申请应答里的状态（SUCCESS、PROCESSING 等），为空时是 PROCESSING。
func (s *Server) RefundState(state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refundState = state
}

// SettleRefund 模拟退款单状态变化：之后查询返回 state；成功时带上成功时间 at。返回变化后的退款，用来构造退款通知。
func (s *Server) SettleRefund(outRefundNo, state string, at time.Time) wechatpay.Refund {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.refunds[outRefundNo]
	r.Status, r.SuccessTime = state, ""
	if state == wechatpay.RefundSuccess {
		r.SuccessTime = at.Format(time.RFC3339)
	}
	s.refunds[outRefundNo] = r
	return r
}

// Refunds 是受理过的退款单数（同一个退款单号重复申请只算一次）。
func (s *Server) Refunds() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.refunds)
}

// refundErrorStatus 是申请退款的错误码对应的 HTTP 状态码。
var refundErrorStatus = map[string]int{
	"PARAM_ERROR": 400, "INVALID_REQUEST": 400, "NOT_ENOUGH": 403, "USER_ACCOUNT_ABNORMAL": 403, "NO_AUTH": 403,
	"RESOURCE_NOT_EXISTS": 404, "FREQUENCY_LIMITED": 429, "SYSTEM_ERROR": 500,
}

// RejectPrepay 让之后的下单返回 403 和错误码 code（如 OUT_TRADE_NO_USED）；code 为空时恢复正常。
func (s *Server) RejectPrepay(code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rejectPrepay = code
}

// NewServer 启动假服务器，测试结束时关闭。
func NewServer(t *testing.T) *Server {
	t.Helper()
	s := &Server{paid: map[string]wechatpay.Transaction{}, closed: map[string]bool{}, orders: map[string]bool{},
		refunds: map[string]wechatpay.Refund{}}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	s.URL = ts.URL
	return s
}

var authPattern = regexp.MustCompile(`^WECHATPAY2-SHA256-RSA2048 mchid="(\d+)",nonce_str="(\w+)",timestamp="(\d+)",serial_no="(\w+)",signature="([^"]+)"$`)

func verify(key *rsa.PublicKey, msg, sig string) bool {
	raw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		return false
	}
	sum := sha256.Sum256([]byte(msg))
	return rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], raw) == nil
}

// VerifyInvokeSign 验证调起支付参数的签名：lines 是签名串的各行。
func VerifyInvokeSign(sig string, lines ...string) bool {
	return verify(MerchantPublicKey(), strings.Join(lines, "\n")+"\n", sig)
}

// VerifyRequest 按微信支付的规则校验请求的 Authorization 签名：商户号、证书序列号和商户私钥的签名都要对。
func VerifyRequest(r *http.Request, body []byte) bool {
	m := authPattern.FindStringSubmatch(r.Header.Get("Authorization"))
	return m != nil && m[1] == MchID && m[4] == CertSerial &&
		verify(MerchantPublicKey(), r.Method+"\n"+r.URL.RequestURI()+"\n"+m[3]+"\n"+m[2]+"\n"+string(body)+"\n", m[5])
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	if !VerifyRequest(r, raw) {
		reply(w, http.StatusUnauthorized, `{"code":"SIGN_ERROR","message":"签名错误"}`)
		return
	}
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Requests = append(s.Requests, Request{Method: r.Method, Path: r.URL.Path, Body: body})
	const refundPrefix = "/v3/refund/domestic/refunds"
	switch {
	case r.Method == http.MethodPost && r.URL.Path == refundPrefix:
		s.createRefund(w, raw)
		return
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, refundPrefix+"/"):
		rf, ok := s.refunds[strings.TrimPrefix(r.URL.Path, refundPrefix+"/")]
		if !ok {
			reply(w, http.StatusNotFound, `{"code":"RESOURCE_NOT_EXISTS","message":"退款单不存在"}`)
			return
		}
		data, _ := json.Marshal(rf)
		reply(w, 200, string(data))
		return
	}
	const prefix = "/v3/pay/transactions/"
	switch path := strings.TrimPrefix(r.URL.Path, prefix); {
	case r.Method == http.MethodPost && (path == "native" || path == "h5" || path == "jsapi" || path == "app"):
		if s.rejectPrepay != "" {
			reply(w, http.StatusForbidden, `{"code":"`+s.rejectPrepay+`","message":"rejected"}`)
			return
		}
		no, _ := body["out_trade_no"].(string)
		s.orders[no] = true
		switch path {
		case "native":
			reply(w, 200, `{"code_url":"weixin://wxpay/bizpayurl/up?pr=`+no+`"}`)
		case "h5":
			reply(w, 200, `{"h5_url":"https://wx.tenpay.com/cgi-bin/mmpayweb-bin/checkmweb?prepay_id=`+no+`"}`)
		default:
			reply(w, 200, `{"prepay_id":"wx`+no+`"}`)
		}
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/close"):
		s.closed[strings.TrimSuffix(strings.TrimPrefix(path, "out-trade-no/"), "/close")] = true
		reply(w, http.StatusNoContent, "")
	case r.Method == http.MethodGet && strings.HasPrefix(path, "out-trade-no/"):
		no := strings.TrimPrefix(path, "out-trade-no/")
		tx, ok := s.paid[no]
		switch {
		case ok:
		case s.closed[no]:
			tx = wechatpay.Transaction{OutTradeNo: no, TradeState: wechatpay.TradeStateClosed}
		case s.orders[no]:
			tx = wechatpay.Transaction{OutTradeNo: no, TradeState: wechatpay.TradeStateNotPay}
		default:
			reply(w, http.StatusNotFound, `{"code":"ORDER_NOT_EXIST","message":"订单不存在"}`)
			return
		}
		tx.MchID = MchID
		data, _ := json.Marshal(tx)
		reply(w, 200, string(data))
	default:
		reply(w, http.StatusNotFound, `{"code":"NOT_FOUND","message":"no such api"}`)
	}
}

// createRefund 受理退款：同一个退款单号重复申请返回第一次受理的退款；订单没有支付过时返回 RESOURCE_NOT_EXISTS。
func (s *Server) createRefund(w http.ResponseWriter, raw []byte) {
	if s.rejectRefund != "" {
		reply(w, refundErrorStatus[s.rejectRefund], `{"code":"`+s.rejectRefund+`","message":"rejected"}`)
		return
	}
	var req struct {
		OutTradeNo  string `json:"out_trade_no"`
		OutRefundNo string `json:"out_refund_no"`
		Amount      struct {
			Refund int64 `json:"refund"`
			Total  int64 `json:"total"`
		} `json:"amount"`
	}
	_ = json.Unmarshal(raw, &req)
	rf, ok := s.refunds[req.OutRefundNo]
	if !ok {
		tx, paid := s.paid[req.OutTradeNo]
		if !paid {
			reply(w, http.StatusNotFound, `{"code":"RESOURCE_NOT_EXISTS","message":"订单不存在"}`)
			return
		}
		if req.Amount.Total != tx.Amount.Total || req.Amount.Refund <= 0 || req.Amount.Refund > tx.Amount.Total {
			reply(w, http.StatusBadRequest, `{"code":"INVALID_REQUEST","message":"退款金额有误"}`)
			return
		}
		rf = wechatpay.Refund{OutTradeNo: req.OutTradeNo, TransactionID: tx.TransactionID, OutRefundNo: req.OutRefundNo,
			RefundID: "5030" + req.OutRefundNo, Status: wechatpay.RefundProcessing, UserReceivedAccount: "支付用户零钱"}
		rf.Amount.Refund, rf.Amount.Total, rf.Amount.Currency = req.Amount.Refund, req.Amount.Total, "CNY"
		if s.refundState != "" {
			rf.Status = s.refundState
		}
		if rf.Status == wechatpay.RefundSuccess {
			rf.SuccessTime = time.Now().Format(time.RFC3339)
		}
		s.refunds[req.OutRefundNo] = rf
	}
	data, _ := json.Marshal(rf)
	reply(w, 200, string(data))
}

// reply 写应答，2xx 的按微信支付公钥模式签名。
func reply(w http.ResponseWriter, status int, body string) {
	if status < 300 {
		for k, v := range SignedHeader(body, time.Now()) {
			w.Header()[k] = v
		}
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

// SignedHeader 是微信支付给 body 签名后的应答头或通知头。
func SignedHeader(body string, at time.Time) http.Header {
	_, w := keys()
	ts, n := strconv.FormatInt(at.Unix(), 10), rand.Text()
	sum := sha256.Sum256([]byte(ts + "\n" + n + "\n" + body + "\n"))
	sig, err := rsa.SignPKCS1v15(nil, w, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	h := http.Header{}
	h.Set(wechatpay.HeaderSerial, PublicKeyID)
	h.Set(wechatpay.HeaderTimestamp, ts)
	h.Set(wechatpay.HeaderNonce, n)
	h.Set(wechatpay.HeaderSignature, base64.StdEncoding.EncodeToString(sig))
	return h
}

// Paid 是一笔支付成功的交易。
func Paid(appID, outTradeNo, transactionID string, total int64, at time.Time) wechatpay.Transaction {
	tx := wechatpay.Transaction{
		AppID: appID, MchID: MchID, OutTradeNo: outTradeNo, TransactionID: transactionID, TradeType: "NATIVE",
		TradeState: wechatpay.TradeStateSuccess, SuccessTime: at.Format(time.RFC3339),
	}
	tx.Amount.Total, tx.Amount.PayerTotal, tx.Amount.Currency, tx.Amount.PayerCurrency = total, total, "CNY", "CNY"
	return tx
}

// Pay 模拟用户付款：之后查单返回这笔交易。
func (s *Server) Pay(tx wechatpay.Transaction) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paid[tx.OutTradeNo] = tx
}

// Closed 报告订单号有没有被关单。
func (s *Server) Closed(outTradeNo string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed[outTradeNo]
}

// Notification 构造一条支付成功通知（AEAD_AES_256_GCM 加密、签名），返回请求头和原始请求体。
func Notification(id string, tx wechatpay.Transaction) (http.Header, []byte) {
	return NotificationAt(id, tx, time.Now())
}

// NotificationAt 同 Notification，签名的时间戳是 at。
func NotificationAt(id string, tx wechatpay.Transaction, at time.Time) (http.Header, []byte) {
	return notification(id, wechatpay.EventTransactionSuccess, "支付成功", "transaction", tx, at)
}

// RefundNotification 构造一条退款通知：eventType 是 REFUND.SUCCESS、REFUND.ABNORMAL 或 REFUND.CLOSED，r 的状态写进
// refund_status（通知里没有 status 字段）。
func RefundNotification(id, eventType string, r wechatpay.Refund) (http.Header, []byte) {
	return RefundNotificationAt(id, eventType, r, time.Now())
}

// RefundNotificationAt 同 RefundNotification，签名的时间戳是 at。
func RefundNotificationAt(id, eventType string, r wechatpay.Refund, at time.Time) (http.Header, []byte) {
	if r.MchID == "" {
		r.MchID = MchID
	}
	r.RefundStatus, r.Status = r.State(), ""
	return notification(id, eventType, "退款状态变化", "refund", r, at)
}

// notification 构造一条通知：resource 按 AEAD_AES_256_GCM 加密，附加数据是 originalType。
func notification(id, eventType, summary, originalType string, resource any, at time.Time) (http.Header, []byte) {
	plain, err := json.Marshal(resource)
	if err != nil {
		panic(err)
	}
	block, err := aes.NewCipher([]byte(APIv3Key))
	if err != nil {
		panic(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	nonce := rand.Text()[:12]
	body, err := json.Marshal(wechatpay.Notification{
		ID: id, CreateTime: at.Format(time.RFC3339), EventType: eventType, ResourceType: "encrypt-resource", Summary: summary,
		Resource: wechatpay.Resource{
			Algorithm: "AEAD_AES_256_GCM", OriginalType: originalType, AssociatedData: originalType, Nonce: nonce,
			Ciphertext: base64.StdEncoding.EncodeToString(gcm.Seal(nil, []byte(nonce), plain, []byte(originalType))),
		},
	})
	if err != nil {
		panic(err)
	}
	return SignedHeader(string(body), at), body
}
