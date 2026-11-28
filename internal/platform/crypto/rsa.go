package crypto

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// ParseRSAPrivateKey 解析配置里的 RSA 私钥：base64 的 PKCS#8 或 PKCS#1 DER（PEM 文件去掉首尾两行后的内容，换行和空白
// 可以保留）。支付渠道的商户私钥、应用私钥都用它。
func ParseRSAPrivateKey(s string) (*rsa.PrivateKey, error) {
	der, err := decodeBase64DER(s)
	if err != nil {
		return nil, fmt.Errorf("rsa private key: %w", err)
	}
	if key, err := x509.ParsePKCS8PrivateKey(der); err == nil {
		rsaKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("rsa private key: PKCS#8 key is not RSA")
		}
		return rsaKey, nil
	}
	key, err := x509.ParsePKCS1PrivateKey(der)
	if err != nil {
		return nil, errors.New("rsa private key: neither PKCS#8 nor PKCS#1 DER")
	}
	return key, nil
}

// ParseRSAPublicKey 解析配置里的 RSA 公钥：base64 的 PKIX（SubjectPublicKeyInfo）DER。
func ParseRSAPublicKey(s string) (*rsa.PublicKey, error) {
	der, err := decodeBase64DER(s)
	if err != nil {
		return nil, fmt.Errorf("rsa public key: %w", err)
	}
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("rsa public key: %w", err)
	}
	rsaKey, ok := key.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("rsa public key: not RSA")
	}
	return rsaKey, nil
}

func decodeBase64DER(s string) ([]byte, error) {
	der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(s), ""))
	if err != nil {
		return nil, fmt.Errorf("not base64: %w", err)
	}
	return der, nil
}
