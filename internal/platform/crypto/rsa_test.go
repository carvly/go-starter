package crypto_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"strings"
	"testing"

	"app.local/internal/platform/crypto"
)

// wrap 按 PEM 的习惯每 64 个字符换行：配置里可以直接贴 PEM 去掉首尾两行后的内容。
func wrap(b []byte) string {
	s := base64.StdEncoding.EncodeToString(b)
	var out strings.Builder
	for i := 0; i < len(s); i += 64 {
		out.WriteString(s[i:min(i+64, len(s))] + "\n")
	}
	return out.String()
}

func TestParseRSAKeys(t *testing.T) {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, _ := x509.MarshalPKCS8PrivateKey(k)
	for name, s := range map[string]string{"PKCS8": wrap(pkcs8), "PKCS1": wrap(x509.MarshalPKCS1PrivateKey(k))} {
		if got, err := crypto.ParseRSAPrivateKey(s); err != nil || !got.Equal(k) {
			t.Errorf("%s：%v", name, err)
		}
	}
	pub, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if got, err := crypto.ParseRSAPublicKey(wrap(pub)); err != nil || !got.Equal(&k.PublicKey) {
		t.Errorf("公钥：%v", err)
	}

	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ecPriv, _ := x509.MarshalPKCS8PrivateKey(ec)
	ecPub, _ := x509.MarshalPKIXPublicKey(&ec.PublicKey)
	for name, err := range map[string]error{
		"不是 base64": func() error { _, err := crypto.ParseRSAPrivateKey("not base64!"); return err }(),
		"不是 DER":    func() error { _, err := crypto.ParseRSAPrivateKey("aGVsbG8="); return err }(),
		"私钥不是 RSA":  func() error { _, err := crypto.ParseRSAPrivateKey(wrap(ecPriv)); return err }(),
		"公钥不是 RSA":  func() error { _, err := crypto.ParseRSAPublicKey(wrap(ecPub)); return err }(),
		"公钥不是 PKIX": func() error {
			_, err := crypto.ParseRSAPublicKey(wrap(x509.MarshalPKCS1PublicKey(&k.PublicKey)))
			return err
		}(),
	} {
		if err == nil {
			t.Errorf("%s 应当报错", name)
		}
	}
}
