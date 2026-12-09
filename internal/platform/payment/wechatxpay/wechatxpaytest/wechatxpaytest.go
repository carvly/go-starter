// Package wechatxpaytest 是小程序虚拟支付的假服务器和推送构造器：校验请求的鉴权和参数与官方协议一致，按测试设定的订单
// 状态应答；构造的推送走真实的安全模式加密，能被 push.Codec 解开。
package wechatxpaytest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"

	"app.local/internal/platform/payment/wechatxpay"
	"app.local/internal/platform/wechat/push"
)

// 测试固定的凭证。
const (
	AppID          = "wxtestminiapp0001"
	AppKey         = "test-app-key"
	OfferID        = "1450000001"
	AccessToken    = "test-access-token"
	PushToken      = "test-push-token"
	EncodingAESKey = "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
)

// Server 是假的 api.weixin.qq.com：stable_token、query_order、notify_provide_goods。
type Server struct {
	*httptest.Server
	t  *testing.T
	mu sync.Mutex
	// Orders 是按我方订单号的订单状态；没有的订单查单返回 QueryNotFoundCode（为 0 时返回 errcode -1）。
	orders map[string]*wechatxpay.Order
	// Provided 是收到的通知已发货的订单号（含重复的）。
	Provided []string
	// Queries 是收到的查单次数。
	Queries int
	// QueryErr 不为 0 时查单返回这个 errcode。
	QueryErr int
	// Tokens 是收到的 stable_token 请求次数。
	Tokens int
}

// NewServer 启动假服务器，测试结束时关闭。
func NewServer(t *testing.T) *Server {
	s := &Server{t: t, orders: map[string]*wechatxpay.Order{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// SetOrder 设定一笔订单在渠道里的状态。
func (s *Server) SetOrder(o wechatxpay.Order) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.orders[o.OrderID] = &o
}

// Order 是渠道里这笔订单现在的状态。
func (s *Server) Order(orderID string) (wechatxpay.Order, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.orders[orderID]
	if !ok {
		return wechatxpay.Order{}, false
	}
	return *o, true
}

func (s *Server) reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.URL.Path == "/cgi-bin/stable_token" {
		s.mu.Lock()
		s.Tokens++
		s.mu.Unlock()
		s.reply(w, map[string]any{"access_token": AccessToken, "expires_in": 7200})
		return
	}
	if r.URL.Query().Get("access_token") != AccessToken {
		s.t.Errorf("wechatxpaytest: %s 的 access_token 不对", r.URL.Path)
	}
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		s.t.Errorf("wechatxpaytest: %s 的请求体不是 JSON", r.URL.Path)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.URL.Path {
	case "/xpay/query_order":
		s.Queries++
		if r.URL.Query().Get("pay_sig") != wechatxpay.PaySig(AppKey, r.URL.Path, body) {
			s.t.Errorf("wechatxpaytest: query_order 的 pay_sig 不对")
		}
		if req["openid"] == nil || req["env"] == nil {
			s.t.Errorf("wechatxpaytest: query_order 缺 openid 或 env：%s", body)
		}
		if s.QueryErr != 0 {
			s.reply(w, map[string]any{"errcode": s.QueryErr, "errmsg": "fake error"})
			return
		}
		o, ok := s.orders[fmt.Sprint(req["order_id"])]
		if !ok {
			s.reply(w, map[string]any{"errcode": -1, "errmsg": "fake: order not found"})
			return
		}
		s.reply(w, map[string]any{"errcode": 0, "order": o})
	case "/xpay/notify_provide_goods":
		if r.URL.Query().Has("pay_sig") || req["openid"] != nil {
			s.t.Errorf("wechatxpaytest: notify_provide_goods 只要 access_token，不带 pay_sig、openid")
		}
		id := fmt.Sprint(req["order_id"])
		s.Provided = append(s.Provided, id)
		if o, ok := s.orders[id]; ok && o.Status == wechatxpay.StatusPaid {
			o.Status = wechatxpay.StatusProvided
		}
		s.reply(w, map[string]any{"errcode": 0})
	default:
		s.t.Errorf("wechatxpaytest: 未预期的请求 %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

// Push 构造一条安全模式的推送（查询参数和包体），明文是 event 的 JSON。
func Push(t *testing.T, event any) (url.Values, []byte) {
	t.Helper()
	plain, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	c, err := push.New(push.Config{AppID: AppID, Token: PushToken, EncodingAESKey: EncodingAESKey})
	if err != nil {
		t.Fatal(err)
	}
	// 请求的 msg_signature 与应答的 MsgSignature 是同一个算法（sort(token, timestamp, nonce, Encrypt) 的 SHA-1）。
	const timestamp, nonce = 1765000000, "123456"
	enc, err := c.EncryptReply(plain, nonce, timestamp)
	if err != nil {
		t.Fatal(err)
	}
	var r push.Reply
	if err := json.Unmarshal(enc, &r); err != nil {
		t.Fatal(err)
	}
	q := url.Values{"timestamp": {strconv.Itoa(timestamp)}, "nonce": {nonce}, "encrypt_type": {"aes"},
		"msg_signature": {r.MsgSignature}, "openid": {"o-test"}}
	body, err := json.Marshal(map[string]string{"ToUserName": "gh_test", "Encrypt": r.Encrypt})
	if err != nil {
		t.Fatal(err)
	}
	return q, body
}
