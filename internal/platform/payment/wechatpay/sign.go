package wechatpay

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// 应答和通知的签名头。
const (
	HeaderSerial    = "Wechatpay-Serial"
	HeaderSignature = "Wechatpay-Signature"
	HeaderTimestamp = "Wechatpay-Timestamp"
	HeaderNonce     = "Wechatpay-Nonce"
)

// ErrSignature 是应答或通知的签名验证不通过（包括签名探测流量）。
var ErrSignature = errors.New("signature verification failed")

// maxClockSkew 是应答和通知的时间戳与本机时间最多差多少，超过的按重放拒绝。
const maxClockSkew = 5 * time.Minute

// sign 是 SHA256 with RSA 签名，返回 base64。签名串由调用方按各自的规则拼好，每行以 \n 结尾。
func (c *Client) sign(lines ...string) (string, error) {
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n") + "\n"))
	sig, err := rsa.SignPKCS1v15(nil, c.cfg.PrivateKey, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("sign: %w", err)
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

// nonce 是 26 位随机串（base32，128 位随机数），满足微信支付"不超过 32 位"的要求。
func nonce() string { return rand.Text() }

// authorization 是请求的 Authorization 头：签名串是方法、路径（含查询串）、时间戳、随机串、请求体五行。
func (c *Client) authorization(method, path string, body []byte) (string, error) {
	ts, n := strconv.FormatInt(c.cfg.Now().Unix(), 10), nonce()
	sig, err := c.sign(method, path, ts, n, string(body))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`WECHATPAY2-SHA256-RSA2048 mchid="%s",nonce_str="%s",timestamp="%s",serial_no="%s",signature="%s"`,
		c.cfg.MchID, n, ts, c.cfg.CertSerial, sig), nil
}

// verify 用微信支付公钥验证应答或通知的签名：签名串是时间戳、随机串、原始报文三行。公钥 ID 不符、时间戳偏差超过
// maxClockSkew 都按验签失败处理。
func (c *Client) verify(h http.Header, body []byte) error {
	if serial := h.Get(HeaderSerial); serial != c.cfg.PublicKeyID {
		return fmt.Errorf("%w: unknown key %q", ErrSignature, serial)
	}
	ts, n := h.Get(HeaderTimestamp), h.Get(HeaderNonce)
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || n == "" {
		return fmt.Errorf("%w: missing timestamp or nonce", ErrSignature)
	}
	if skew := c.cfg.Now().Sub(time.Unix(sec, 0)); skew > maxClockSkew || skew < -maxClockSkew {
		return fmt.Errorf("%w: timestamp %s is %s off", ErrSignature, ts, skew)
	}
	sig, err := base64.StdEncoding.DecodeString(h.Get(HeaderSignature))
	if err != nil {
		return fmt.Errorf("%w: malformed signature", ErrSignature)
	}
	sum := sha256.Sum256([]byte(ts + "\n" + n + "\n" + string(body) + "\n"))
	if err := rsa.VerifyPKCS1v15(c.cfg.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
		return fmt.Errorf("%w: %v", ErrSignature, err)
	}
	return nil
}
