package storejws_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"strconv"
	"strings"
	"testing"
	"time"

	"app.local/internal/platform/payment/storejws"
)

type fixture struct {
	root *x509.Certificate
	key  *ecdsa.PrivateKey
	cert *x509.Certificate
}

func newFixture(t *testing.T, oid string, notAfter time.Time) fixture {
	t.Helper()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rootTemplate := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "root"},
		NotBefore: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2040, 1, 1, 0, 0, 0, 0, time.UTC),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTemplate, rootTemplate, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	root, err := x509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTemplate := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "store"},
		NotBefore: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: notAfter, KeyUsage: x509.KeyUsageDigitalSignature}
	if oid != "" {
		leafTemplate.UnknownExtKeyUsage = []asn1.ObjectIdentifier{mustOID(t, oid)}
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, root, &leafKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(leafDER)
	if err != nil {
		t.Fatal(err)
	}
	return fixture{root: root, key: leafKey, cert: leaf}
}

func mustOID(t *testing.T, value string) asn1.ObjectIdentifier {
	t.Helper()
	var oid asn1.ObjectIdentifier
	for _, part := range strings.Split(value, ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			t.Fatal(err)
		}
		oid = append(oid, n)
	}
	return oid
}

func (f fixture) sign(t *testing.T, alg string, payload any) string {
	t.Helper()
	h, err := json.Marshal(map[string]any{"alg": alg, "x5c": []string{base64.StdEncoding.EncodeToString(f.cert.Raw)}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	signed := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(p)
	digest := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, f.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	sig := append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	return signed + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestVerify(t *testing.T) {
	signedAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	f := newFixture(t, "1.2.840.113635.100.6.11.1", time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	data := f.sign(t, "ES256", map[string]any{"signedDate": signedAt.UnixMilli(), "transactionId": "txn"})
	var out struct {
		TransactionID string `json:"transactionId"`
	}
	got, err := storejws.Verify(data, f.root, &out)
	if err != nil || !got.Equal(signedAt) || out.TransactionID != "txn" {
		t.Fatalf("Verify = %s, %+v, %v", got, out, err)
	}
	if _, err := storejws.Verify(data, f.root, nil); err != nil {
		t.Fatalf("现在已经过期的叶证书应按 signedDate 验证：%v", err)
	}
}

func TestVerifyRejectsInvalidInputs(t *testing.T) {
	signedAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	valid := newFixture(t, "1.2.840.113635.100.6.11.1", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	other := newFixture(t, "1.2.840.113635.100.6.11.1", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	noOID := newFixture(t, "", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	expired := newFixture(t, "1.2.840.113635.100.6.11.1", time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	payload := map[string]any{"signedDate": signedAt.UnixMilli()}
	data := valid.sign(t, "ES256", payload)
	tampered := tamperSignature(t, data)
	for name, test := range map[string]struct {
		data string
		root *x509.Certificate
	}{
		"错误根":      {data, other.root},
		"错误算法":     {valid.sign(t, "RS256", payload), valid.root},
		"缺少 OID":   {noOID.sign(t, "ES256", payload), noOID.root},
		"签名时证书已过期": {expired.sign(t, "ES256", payload), expired.root},
		"签名被改":     {tampered, valid.root},
		"格式错误":     {"not-a-jws", valid.root},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := storejws.Verify(test.data, test.root, nil); !errors.Is(err, storejws.ErrInvalid) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

// tamperSignature 翻转 JWS 签名的一个位：只改 base64 末尾字符时，被改的位可能恰好不变（约 1/256），签名仍然有效。
func tamperSignature(t *testing.T, jws string) string {
	t.Helper()
	i := strings.LastIndex(jws, ".")
	sig, err := base64.RawURLEncoding.DecodeString(jws[i+1:])
	if err != nil || len(sig) == 0 {
		t.Fatalf("签名不是 base64url：%v", err)
	}
	sig[0] ^= 1
	return jws[:i+1] + base64.RawURLEncoding.EncodeToString(sig)
}
