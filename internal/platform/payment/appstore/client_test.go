package appstore_test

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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"app.local/internal/platform/payment/appstore"
)

type appleFixture struct {
	root *x509.Certificate
	key  *ecdsa.PrivateKey
	cert *x509.Certificate
}

func newAppleFixture(t *testing.T) appleFixture {
	t.Helper()
	rootKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rootTemplate := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "root"}, IsCA: true,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter: time.Date(2040, 1, 1, 0, 0, 0, 0, time.UTC)}
	rootDER, _ := x509.CreateCertificate(rand.Reader, rootTemplate, rootTemplate, &rootKey.PublicKey, rootKey)
	root, _ := x509.ParseCertificate(rootDER)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leafTemplate := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "leaf"},
		UnknownExtKeyUsage: []asn1.ObjectIdentifier{{1, 2, 840, 113635, 100, 6, 11, 1}}, KeyUsage: x509.KeyUsageDigitalSignature,
		NotBefore: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2040, 1, 1, 0, 0, 0, 0, time.UTC)}
	leafDER, _ := x509.CreateCertificate(rand.Reader, leafTemplate, root, &leafKey.PublicKey, rootKey)
	leaf, _ := x509.ParseCertificate(leafDER)
	return appleFixture{root: root, key: leafKey, cert: leaf}
}

func (f appleFixture) sign(t *testing.T, payload any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]any{"alg": "ES256", "x5c": []string{base64.StdEncoding.EncodeToString(f.cert.Raw)}})
	body, _ := json.Marshal(payload)
	signed := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(body)
	digest := sha256.Sum256([]byte(signed))
	r, s, _ := ecdsa.Sign(rand.Reader, f.key, digest[:])
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	return signed + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func (f appleFixture) client(t *testing.T, baseURL string) *appstore.Client {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	client, err := appstore.New(appstore.Config{IssuerID: "issuer", KeyID: "key", PrivateKey: key, BundleID: "com.example.app",
		AppID: "12345", RootCA: f.root, Environment: appstore.EnvironmentSandbox, BaseURL: baseURL,
		Now: func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func (f appleFixture) transaction(t *testing.T) string {
	t.Helper()
	return f.sign(t, map[string]any{"transactionId": "txn-1", "originalTransactionId": "original-1", "bundleId": "com.example.app",
		"productId": "pro.monthly", "subscriptionGroupIdentifier": "group", "purchaseDate": 1700000000000,
		"expiresDate": 1700001000000, "signedDate": 1700000000000, "type": "Auto-Renewable Subscription",
		"inAppOwnershipType": "PURCHASED", "environment": "Sandbox", "price": 58000, "currency": "CNY"})
}

func TestNotificationVerifiesInnerTransactionsIndependently(t *testing.T) {
	f := newAppleFixture(t)
	client := f.client(t, "https://example.com")
	transaction := f.transaction(t)
	renewal := f.sign(t, map[string]any{"originalTransactionId": "original-1", "autoRenewProductId": "pro.monthly",
		"productId": "pro.monthly", "autoRenewStatus": 1, "environment": "Sandbox", "signedDate": 1700000000000})
	payload := f.sign(t, map[string]any{"notificationType": "DID_RENEW", "notificationUUID": "notification-1", "signedDate": 1700000001000,
		"data": map[string]any{"bundleId": "com.example.app", "environment": "Sandbox", "signedTransaction": transaction, "signedRenewalInfo": renewal}})
	body, _ := json.Marshal(map[string]string{"signedPayload": payload})
	n, err := client.ParseNotification(body)
	if err != nil || n.Transaction == nil || n.Transaction.TransactionID != "txn-1" || n.Renewal == nil || n.Renewal.AutoRenewProductID != "pro.monthly" {
		t.Fatalf("ParseNotification = %+v, %v", n, err)
	}

	invalidInner := tamperSignature(t, transaction)
	badPayload := f.sign(t, map[string]any{"notificationType": "DID_RENEW", "notificationUUID": "notification-2", "signedDate": 1700000001000,
		"data": map[string]any{"bundleId": "com.example.app", "environment": "Sandbox", "signedTransaction": invalidInner}})
	badBody, _ := json.Marshal(map[string]string{"signedPayload": badPayload})
	if _, err := client.ParseNotification(badBody); !errors.Is(err, appstore.ErrInvalid) {
		t.Fatalf("外层有效不能信任无效内层 JWS：%v", err)
	}
}

func TestServerAPIClaimsHistoryQueryAndErrors(t *testing.T) {
	f := newAppleFixture(t)
	var token string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		parts := strings.Split(token, ".")
		if len(parts) != 3 {
			t.Errorf("Bearer 不是 JWT：%q", token)
		} else {
			claimsBytes, _ := base64.RawURLEncoding.DecodeString(parts[1])
			var claims map[string]any
			_ = json.Unmarshal(claimsBytes, &claims)
			if claims["iss"] != "issuer" || claims["aud"] != "appstoreconnect-v1" || claims["bid"] != "com.example.app" ||
				claims["exp"].(float64)-claims["iat"].(float64) != 900 {
				t.Errorf("JWT claims：%v", claims)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/inApps/v1/subscriptions/original-1":
			_, _ = w.Write([]byte(`{"bundleId":"com.example.app","environment":"Sandbox","data":[]}`))
		case "/inApps/v2/history/original-1":
			if r.URL.Query().Get("revision") != "revision-1" || r.URL.Query().Get("sort") != "ASCENDING" ||
				r.URL.Query().Get("productType") != "AUTO_RENEWABLE" || r.URL.Query().Get("subscriptionGroupIdentifier") != "group" {
				t.Errorf("History query：%s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"bundleId":"com.example.app","environment":"Sandbox","revision":"revision-2","hasMore":false,"signedTransactions":[]}`))
		case "/inApps/v2/history/bad-revision":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errorCode":4000005,"errorMessage":"Invalid request revision."}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := f.client(t, server.URL)
	if _, err := client.Status(t.Context(), "original-1"); err != nil {
		t.Fatal(err)
	}
	firstToken := token
	history, err := client.History(t.Context(), "original-1", "group", "revision-1")
	if err != nil || history.Revision != "revision-2" || token != firstToken {
		t.Fatalf("History = %+v, %v；短期 token 应复用", history, err)
	}
	if _, err := client.History(t.Context(), "bad-revision", "group", "bad"); !errors.Is(err, appstore.ErrInvalidRevision) {
		t.Fatalf("InvalidRequestRevision 分类：%v", err)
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
