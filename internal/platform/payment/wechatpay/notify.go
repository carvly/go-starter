package wechatpay

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
)

// 通知的 event_type：支付成功，以及退款单变为成功、异常、关闭（退款通知只在这三种状态变化时发送）。
const (
	EventTransactionSuccess = "TRANSACTION.SUCCESS"
	EventRefundSuccess      = "REFUND.SUCCESS"
	EventRefundAbnormal     = "REFUND.ABNORMAL"
	EventRefundClosed       = "REFUND.CLOSED"
)

// IsRefundEvent 报告 event_type 是不是退款通知。
func IsRefundEvent(eventType string) bool {
	return eventType == EventRefundSuccess || eventType == EventRefundAbnormal || eventType == EventRefundClosed
}

// Notification 是一条通知（验签通过后），Resource 是加密的业务数据。
type Notification struct {
	ID           string   `json:"id"`
	CreateTime   string   `json:"create_time"`
	EventType    string   `json:"event_type"`
	ResourceType string   `json:"resource_type"`
	Summary      string   `json:"summary"`
	Resource     Resource `json:"resource"`
}

// Resource 是 AEAD_AES_256_GCM 加密的业务数据。
type Resource struct {
	Algorithm      string `json:"algorithm"`
	Ciphertext     string `json:"ciphertext"`
	AssociatedData string `json:"associated_data"`
	Nonce          string `json:"nonce"`
	OriginalType   string `json:"original_type"`
}

// ParseNotification 验证通知的签名并解析，body 必须是未经改动的原始请求体。验签失败返回 ErrSignature
// （包括签名探测流量），按要求应答 4xx/5xx 让微信支付重发。
func (c *Client) ParseNotification(h http.Header, body []byte) (*Notification, error) {
	if err := c.verify(h, body); err != nil {
		return nil, fmt.Errorf("wechatpay: notification %w", err)
	}
	var n Notification
	if err := json.Unmarshal(body, &n); err != nil {
		return nil, fmt.Errorf("wechatpay: decode notification: %w", err)
	}
	return &n, nil
}

// DecryptTransaction 解密支付通知里的交易。
func (c *Client) DecryptTransaction(n *Notification) (*Transaction, error) {
	if n.Resource.OriginalType != "transaction" {
		return nil, fmt.Errorf("wechatpay: notification %s carries %q, not a transaction", n.ID, n.Resource.OriginalType)
	}
	plain, err := c.decrypt(n.Resource)
	if err != nil {
		return nil, fmt.Errorf("wechatpay: notification %s: %w", n.ID, err)
	}
	var t Transaction
	if err := json.Unmarshal(plain, &t); err != nil {
		return nil, fmt.Errorf("wechatpay: notification %s: decode transaction: %w", n.ID, err)
	}
	return &t, nil
}

// DecryptRefund 解密退款通知里的退款，状态在 refund_status（Refund.State 取）。
func (c *Client) DecryptRefund(n *Notification) (*Refund, error) {
	if n.Resource.OriginalType != "refund" {
		return nil, fmt.Errorf("wechatpay: notification %s carries %q, not a refund", n.ID, n.Resource.OriginalType)
	}
	plain, err := c.decrypt(n.Resource)
	if err != nil {
		return nil, fmt.Errorf("wechatpay: notification %s: %w", n.ID, err)
	}
	var r Refund
	if err := json.Unmarshal(plain, &r); err != nil {
		return nil, fmt.Errorf("wechatpay: notification %s: decode refund: %w", n.ID, err)
	}
	return &r, nil
}

// decrypt 用 APIv3 密钥按 AEAD_AES_256_GCM 解密（密文末尾 16 字节是认证标签）。
func (c *Client) decrypt(r Resource) ([]byte, error) {
	if r.Algorithm != "AEAD_AES_256_GCM" {
		return nil, fmt.Errorf("unsupported algorithm %q", r.Algorithm)
	}
	ciphertext, err := base64.StdEncoding.DecodeString(r.Ciphertext)
	if err != nil {
		return nil, fmt.Errorf("decode ciphertext: %w", err)
	}
	block, err := aes.NewCipher([]byte(c.cfg.APIv3Key))
	if err != nil {
		return nil, fmt.Errorf("decrypt: %w", err)
	}
	gcm, err := cipher.NewGCMWithNonceSize(block, len(r.Nonce))
	if err != nil {
		return nil, fmt.Errorf("decrypt: %w", err)
	}
	plain, err := gcm.Open(nil, []byte(r.Nonce), ciphertext, []byte(r.AssociatedData))
	if err != nil {
		return nil, fmt.Errorf("decrypt: %w", err)
	}
	return plain, nil
}
