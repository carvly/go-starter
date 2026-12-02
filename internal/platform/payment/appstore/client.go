package appstore

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"app.local/internal/platform/httpclient"
	"app.local/internal/platform/payment/storejws"
)

const sandboxBaseURL = "https://api.storekit-sandbox.itunes.apple.com"

var (
	ErrInvalid             = errors.New("appstore: invalid signed data")
	ErrTransactionNotFound = errors.New("appstore: original transaction not found")
	ErrInvalidRevision     = errors.New("appstore: invalid history revision")
)

type Config struct {
	IssuerID    string
	KeyID       string
	PrivateKey  *ecdsa.PrivateKey
	BundleID    string
	AppID       string
	RootCA      *x509.Certificate
	Environment string
	BaseURL     string
	Metrics     *httpclient.Metrics
	Now         func() time.Time
}

func (c Config) validate() error {
	switch {
	case c.IssuerID == "" || c.KeyID == "" || c.PrivateKey == nil:
		return errors.New("appstore: missing Server API credentials")
	case c.BundleID == "" || c.AppID == "" || c.RootCA == nil:
		return errors.New("appstore: missing application identity or root CA")
	case c.Environment != "" && c.Environment != EnvironmentProduction && c.Environment != EnvironmentSandbox:
		return errors.New("appstore: environment must be production or sandbox")
	}
	return nil
}

type Client struct {
	cfg          Config
	http         *httpclient.Client
	sandboxHTTP  *httpclient.Client
	mu           sync.Mutex
	token        string
	tokenExpires time.Time
}

func New(cfg Config) (*Client, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if cfg.Environment == "" {
		cfg.Environment = EnvironmentProduction
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
		if cfg.Environment == EnvironmentSandbox {
			cfg.BaseURL = sandboxBaseURL
		}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	hc, err := httpclient.New(httpclient.Config{Service: "appstore", BaseURL: cfg.BaseURL, Metrics: cfg.Metrics})
	if err != nil {
		return nil, err
	}
	sandbox, err := httpclient.New(httpclient.Config{Service: "appstore", BaseURL: sandboxBaseURL, Metrics: cfg.Metrics})
	if err != nil {
		return nil, err
	}
	return &Client{cfg: cfg, http: hc, sandboxHTTP: sandbox}, nil
}

func (c *Client) VerifyTransaction(signed string) (Transaction, error) {
	var tx Transaction
	if _, err := storejws.Verify(signed, c.cfg.RootCA, &tx); err != nil {
		return Transaction{}, fmt.Errorf("%w: transaction", ErrInvalid)
	}
	if tx.BundleID != c.cfg.BundleID || tx.Type != "Auto-Renewable Subscription" ||
		tx.TransactionID == "" || tx.OriginalTransactionID == "" || tx.ProductID == "" ||
		tx.PurchaseDate <= 0 || tx.ExpiresDate <= 0 || !c.environmentAllowed(tx.Environment) ||
		(tx.InAppOwnershipType != "PURCHASED" && tx.InAppOwnershipType != "FAMILY_SHARED") {
		return Transaction{}, fmt.Errorf("%w: transaction fields", ErrInvalid)
	}
	return tx, nil
}

func (c *Client) VerifyRenewal(signed string) (RenewalInfo, error) {
	var renewal RenewalInfo
	if _, err := storejws.Verify(signed, c.cfg.RootCA, &renewal); err != nil {
		return RenewalInfo{}, fmt.Errorf("%w: renewal", ErrInvalid)
	}
	if renewal.OriginalTransactionID == "" || (renewal.AutoRenewStatus != 0 && renewal.AutoRenewStatus != 1) ||
		!c.environmentAllowed(renewal.Environment) {
		return RenewalInfo{}, fmt.Errorf("%w: renewal fields", ErrInvalid)
	}
	return renewal, nil
}

func (c *Client) environmentAllowed(environment string) bool {
	if c.cfg.Environment == EnvironmentSandbox {
		return environment == EnvironmentSandbox
	}
	return environment == EnvironmentProduction || environment == EnvironmentSandbox
}

func (c *Client) ParseNotification(body []byte) (Notification, error) {
	var envelope struct {
		SignedPayload string `json:"signedPayload"`
	}
	if json.Unmarshal(body, &envelope) != nil || envelope.SignedPayload == "" {
		return Notification{}, fmt.Errorf("%w: notification envelope", ErrInvalid)
	}
	var n Notification
	if _, err := storejws.Verify(envelope.SignedPayload, c.cfg.RootCA, &n); err != nil {
		return Notification{}, fmt.Errorf("%w: notification", ErrInvalid)
	}
	if n.NotificationUUID == "" || n.NotificationType == "" || n.SignedDate <= 0 {
		return Notification{}, fmt.Errorf("%w: notification fields", ErrInvalid)
	}
	data := n.Data
	if data == nil {
		if n.Summary != nil {
			data = &NotificationData{AppAppleID: n.Summary.AppAppleID, BundleID: n.Summary.BundleID, Environment: n.Summary.Environment}
		} else {
			return n, nil
		}
	}
	if data.BundleID != c.cfg.BundleID || !c.environmentAllowed(data.Environment) ||
		data.AppAppleID != 0 && strconv.FormatInt(data.AppAppleID, 10) != c.cfg.AppID {
		return Notification{}, fmt.Errorf("%w: notification application", ErrInvalid)
	}
	if n.Data != nil && data.SignedTransaction != "" {
		tx, err := c.VerifyTransaction(data.SignedTransaction)
		if err != nil || tx.Environment != data.Environment {
			return Notification{}, fmt.Errorf("%w: notification transaction", ErrInvalid)
		}
		n.Transaction = &tx
	}
	if n.Data != nil && data.SignedRenewalInfo != "" {
		renewal, err := c.VerifyRenewal(data.SignedRenewalInfo)
		if err != nil || renewal.Environment != data.Environment {
			return Notification{}, fmt.Errorf("%w: notification renewal", ErrInvalid)
		}
		n.Renewal = &renewal
	}
	return n, nil
}

type APIError struct {
	Status  int
	Code    int64  `json:"errorCode"`
	Message string `json:"errorMessage"`
}

func (e *APIError) Error() string { return fmt.Sprintf("status %d code %d", e.Status, e.Code) }
func (e *APIError) ErrorType() string {
	switch e.Code {
	case 4000000, 4000002, 4000005, 4000008, 4040005, 4040010:
		return strconv.FormatInt(e.Code, 10)
	}
	return ""
}
func (e *APIError) Is(target error) bool {
	return target == ErrTransactionNotFound && e.Code == 4040005 ||
		target == ErrInvalidRevision && e.Code == 4000005
}

func (c *Client) Status(ctx context.Context, originalTransactionID string) (StatusResponse, error) {
	var out StatusResponse
	err := c.get(ctx, c.http, "get_subscription_statuses", "/inApps/v1/subscriptions/{originalTransactionId}",
		"/inApps/v1/subscriptions/"+url.PathEscape(originalTransactionID), nil, &out)
	if c.cfg.Environment == EnvironmentProduction && errors.Is(err, ErrTransactionNotFound) {
		err = c.get(ctx, c.sandboxHTTP, "get_subscription_statuses", "/inApps/v1/subscriptions/{originalTransactionId}",
			"/inApps/v1/subscriptions/"+url.PathEscape(originalTransactionID), nil, &out)
	}
	if err != nil {
		return StatusResponse{}, err
	}
	if out.BundleID != c.cfg.BundleID || !c.environmentAllowed(out.Environment) ||
		out.AppAppleID != 0 && strconv.FormatInt(out.AppAppleID, 10) != c.cfg.AppID {
		return StatusResponse{}, fmt.Errorf("%w: status response application", ErrInvalid)
	}
	return out, nil
}

func (c *Client) History(ctx context.Context, originalTransactionID, group, revision string) (HistoryResponse, error) {
	query := url.Values{"sort": {"ASCENDING"}, "productType": {"AUTO_RENEWABLE"}, "subscriptionGroupIdentifier": {group}}
	if revision != "" {
		query.Set("revision", revision)
	}
	path := "/inApps/v2/history/" + url.PathEscape(originalTransactionID)
	var out HistoryResponse
	err := c.get(ctx, c.http, "get_transaction_history", "/inApps/v2/history/{originalTransactionId}", path, query, &out)
	if c.cfg.Environment == EnvironmentProduction && errors.Is(err, ErrTransactionNotFound) {
		err = c.get(ctx, c.sandboxHTTP, "get_transaction_history", "/inApps/v2/history/{originalTransactionId}", path, query, &out)
	}
	if err != nil {
		return HistoryResponse{}, err
	}
	if out.BundleID != c.cfg.BundleID || !c.environmentAllowed(out.Environment) ||
		out.AppAppleID != 0 && strconv.FormatInt(out.AppAppleID, 10) != c.cfg.AppID {
		return HistoryResponse{}, fmt.Errorf("%w: history response application", ErrInvalid)
	}
	return out, nil
}

func (c *Client) get(ctx context.Context, hc *httpclient.Client, op, template, path string, query url.Values, out any) error {
	token, err := c.bearerToken()
	if err != nil {
		return err
	}
	req := httpclient.Request{Method: http.MethodGet, Op: op, Template: template, Path: path, Query: query,
		Header: http.Header{"Accept": {"application/json"}, "Authorization": {"Bearer " + token}}}
	return hc.Do(ctx, req, func(r *httpclient.Response) error {
		if !r.OK() {
			apiErr := &APIError{Status: r.Status}
			_ = json.Unmarshal(r.Body, apiErr)
			return apiErr
		}
		if err := json.Unmarshal(r.Body, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		return nil
	})
}

func (c *Client) bearerToken() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.cfg.Now()
	if c.token != "" && now.Add(time.Minute).Before(c.tokenExpires) {
		return c.token, nil
	}
	header, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": c.cfg.KeyID, "typ": "JWT"})
	expires := now.Add(15 * time.Minute)
	claims, _ := json.Marshal(map[string]any{"iss": c.cfg.IssuerID, "iat": now.Unix(), "exp": expires.Unix(),
		"aud": "appstoreconnect-v1", "bid": c.cfg.BundleID})
	signed := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, c.cfg.PrivateKey, digest[:])
	if err != nil {
		return "", fmt.Errorf("appstore: sign Server API token: %w", err)
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	c.token = signed + "." + base64.RawURLEncoding.EncodeToString(signature)
	c.tokenExpires = expires
	return c.token, nil
}
