package alipay

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// ErrSignature 是同步响应或异步通知的签名验证不通过。
var ErrSignature = errors.New("signature verification failed")

// signContent 是待签名串：去掉 exclude 里的参数和空值，按参数名 ASCII 升序拼成 key=value&key=value，值用原文、不做 URL 编码。
func signContent(params url.Values, exclude ...string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		if v := params.Get(k); strings.TrimSpace(v) != "" && !slices.Contains(exclude, k) {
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

func (c *Client) sign(content string) (string, error) {
	sum := sha256.Sum256([]byte(content))
	sig, err := rsa.SignPKCS1v15(nil, c.cfg.PrivateKey, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("alipay: sign: %w", err)
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

func (c *Client) verify(content, sig string) error {
	raw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		return fmt.Errorf("%w: malformed signature", ErrSignature)
	}
	sum := sha256.Sum256([]byte(content))
	if err := rsa.VerifyPKCS1v15(c.cfg.AlipayPublicKey, crypto.SHA256, sum[:], raw); err != nil {
		return fmt.Errorf("%w: %v", ErrSignature, err)
	}
	return nil
}

// signedParams 是一个接口调用的全部参数（公共参数、biz_content 和 sign）：请求签名时除 sign 外都参与，包括 sign_type。
func (c *Client) signedParams(method string, biz any, notifyURL, returnURL string) (url.Values, error) {
	content, err := json.Marshal(biz)
	if err != nil {
		return nil, fmt.Errorf("alipay: %s: encode biz_content: %w", method, err)
	}
	p := url.Values{
		"app_id": {c.cfg.AppID}, "method": {method}, "format": {"JSON"}, "charset": {"utf-8"}, "sign_type": {"RSA2"},
		"timestamp": {c.cfg.Now().In(shanghai).Format(timeLayout)}, "version": {"1.0"}, "biz_content": {string(content)},
	}
	if notifyURL != "" {
		p.Set("notify_url", notifyURL)
	}
	if returnURL != "" {
		p.Set("return_url", returnURL)
	}
	sig, err := c.sign(signContent(p, "sign"))
	if err != nil {
		return nil, err
	}
	p.Set("sign", sig)
	return p, nil
}
