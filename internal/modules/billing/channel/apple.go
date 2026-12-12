package channel

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"uuid"

	"golang.org/x/text/currency"

	"app.local/internal/config"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/payment/appstore"
)

const AppleName = "apple"

type AppleConfig struct {
	IssuerID    string
	KeyID       string
	PrivateKey  string
	BundleID    string
	AppID       string
	RootCA      string
	Environment string
	BaseURL     string
}

var appleEnv = []envVar[AppleConfig]{
	{"APPLE_IAP_ISSUER_ID", func(c *AppleConfig) any { return &c.IssuerID }, false},
	{"APPLE_IAP_KEY_ID", func(c *AppleConfig) any { return &c.KeyID }, false},
	{"APPLE_IAP_PRIVATE_KEY", func(c *AppleConfig) any { return &c.PrivateKey }, true},
	{"APPLE_IAP_BUNDLE_ID", func(c *AppleConfig) any { return &c.BundleID }, false},
	{"APPLE_IAP_APP_ID", func(c *AppleConfig) any { return &c.AppID }, false},
	{"APPLE_IAP_ROOT_CA", func(c *AppleConfig) any { return &c.RootCA }, true},
	{"APPLE_IAP_ENVIRONMENT", func(c *AppleConfig) any { return &c.Environment }, false},
	{"APPLE_IAP_BASE_URL", func(c *AppleConfig) any { return &c.BaseURL }, false},
}

type Apple struct{}

func (Apple) Name() string { return AppleName }

func (Apple) Scenes() []string { return nil }

// Currencies：Apple 按地区定价，订单照实记录 Apple 报告的金额和币种，不参与我方算价。
func (Apple) Currencies() []string { return nil }

func (Apple) EnvVars() []string { return envNames(appleEnv) }

func (d Apple) Load(src *config.Source) (Settings, error) {
	var cfg AppleConfig
	if err := loadEnv(src, appleEnv, &cfg); err != nil {
		return Settings{}, err
	}
	return d.Settings(cfg)
}

func (d Apple) Settings(cfg AppleConfig) (Settings, error) {
	redacted, anySet := redactEnv(appleEnv, &cfg)
	if !anySet {
		return Settings{Redacted: redacted, New: func(Deps) domain.Channel { return &appleChannel{} }}, nil
	}
	if cfg.IssuerID == "" || cfg.KeyID == "" || cfg.BundleID == "" || cfg.AppID == "" {
		return Settings{}, errors.New("APPLE_IAP_ISSUER_ID, KEY_ID, BUNDLE_ID and APP_ID must be configured together")
	}
	keyDER, err := base64.StdEncoding.DecodeString(cfg.PrivateKey)
	if err != nil {
		return Settings{}, fmt.Errorf("APPLE_IAP_PRIVATE_KEY: %w", err)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(keyDER)
	if err != nil {
		return Settings{}, fmt.Errorf("APPLE_IAP_PRIVATE_KEY: %w", err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve.Params().Name != "P-256" {
		return Settings{}, errors.New("APPLE_IAP_PRIVATE_KEY must be a P-256 PKCS#8 private key")
	}
	rootDER, err := base64.StdEncoding.DecodeString(cfg.RootCA)
	if err != nil {
		return Settings{}, fmt.Errorf("APPLE_IAP_ROOT_CA: %w", err)
	}
	root, err := x509.ParseCertificate(rootDER)
	if err != nil || !root.IsCA {
		return Settings{}, errors.New("APPLE_IAP_ROOT_CA must be a base64 DER CA certificate")
	}
	environment := appstore.EnvironmentProduction
	switch strings.ToLower(cfg.Environment) {
	case "", "production":
	case "sandbox":
		environment = appstore.EnvironmentSandbox
	default:
		return Settings{}, errors.New("APPLE_IAP_ENVIRONMENT must be production or sandbox")
	}
	if cfg.BaseURL != "" {
		u, err := url.Parse(cfg.BaseURL)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return Settings{}, errors.New("APPLE_IAP_BASE_URL must be an HTTP(S) origin without path or query")
		}
	}
	protocol := appstore.Config{IssuerID: cfg.IssuerID, KeyID: cfg.KeyID, PrivateKey: key, BundleID: cfg.BundleID,
		AppID: cfg.AppID, RootCA: root, Environment: environment, BaseURL: cfg.BaseURL}
	return Settings{Enabled: true, Redacted: redacted, New: func(deps Deps) domain.Channel {
		protocol.Metrics = deps.HTTPClientMetrics
		client, err := appstore.New(protocol)
		if err != nil {
			panic("billing: Apple config passed Settings but does not build: " + err.Error())
		}
		return &appleChannel{client: client}
	}}, nil
}

type appleChannel struct{ client *appstore.Client }

func (*appleChannel) Name() string                        { return AppleName }
func (*appleChannel) Title() string                       { return "Apple 应用内购买" }
func (*appleChannel) ManageURL() string                   { return "https://apps.apple.com/account/subscriptions" }
func (*appleChannel) ProductKey(productRef string) string { return "productId=" + productRef }

func (*appleChannel) ProductRefKeys() []domain.RefKey {
	return []domain.RefKey{{Key: domain.StoreProductRefKey, Title: "App Store 产品 ID",
		Hint: "这个商品在 App Store Connect 里的产品 ID（例如 com.example.pro.monthly），用户在 Apple 购买后靠它对应到这个商品。"}}
}

func (*appleChannel) RefundGuide() string {
	return "Apple 的订单不能在后台退款，用户需要自己向 Apple 申请；Apple 退款后系统自动收回权益。"
}

func (*appleChannel) PreparePurchase(orderID, productRef string) (*domain.Invocation, error) {
	id, err := uuid.Parse(orderID)
	if err != nil || productRef == "" {
		return nil, domain.ErrPurchaseInvalid
	}
	return &domain.Invocation{Payload: map[string]any{"app_account_token": id.String(), "product_id": productRef}}, nil
}

func (c *appleChannel) VerifyTransaction(signed string) (domain.StoreTransaction, error) {
	if c.client == nil {
		return domain.StoreTransaction{}, domain.ErrChannelUnavailable
	}
	tx, err := c.client.VerifyTransaction(signed)
	if err != nil {
		return domain.StoreTransaction{}, domain.ErrPurchaseInvalid
	}
	return appleTransaction(tx), nil
}

func appleTransaction(tx appstore.Transaction) domain.StoreTransaction {
	amount, currency, known := appleAmount(tx.Price, tx.Currency)
	ownership := domain.OwnershipPurchased
	if tx.InAppOwnershipType == "FAMILY_SHARED" {
		ownership = domain.OwnershipFamilyShared
	}
	return domain.StoreTransaction{
		Channel: AppleName, ChannelApp: tx.BundleID, ChannelGroup: tx.SubscriptionGroupIdentifier,
		ProductRef: tx.ProductID, TransactionID: tx.TransactionID, OriginalTransactionID: tx.OriginalTransactionID,
		AppAccountToken: strings.ToLower(tx.AppAccountToken), AmountCents: amount, Currency: currency, AmountKnown: known,
		Ownership: ownership, Sandbox: tx.Environment == appstore.EnvironmentSandbox, PurchaseDate: tx.PurchasedAt(),
		ExpiresDate: tx.ExpiresAt(), SignedDate: tx.SignedAt(), RevocationDate: tx.RevokedAt(),
	}
}

func appleRenewal(renewal appstore.RenewalInfo) domain.StoreRenewal {
	return domain.StoreRenewal{AutoRenew: renewal.AutoRenewStatus == 1, AutoRenewProductRef: renewal.AutoRenewProductID,
		SignedDate: renewal.SignedAt(), GraceUntil: renewal.GraceUntil()}
}

type appleStatusCandidate struct {
	tx      domain.StoreTransaction
	renewal domain.StoreRenewal
	status  domain.SubscriptionStatus
}

func (c *appleChannel) Status(ctx context.Context, ref, group string) (domain.StoreSnapshot, error) {
	if c.client == nil {
		return domain.StoreSnapshot{}, domain.ErrChannelUnavailable
	}
	response, err := c.client.Status(ctx, ref)
	if err != nil {
		return domain.StoreSnapshot{}, err
	}
	var candidates []appleStatusCandidate
	for _, g := range response.Data {
		if group != "" && g.SubscriptionGroupIdentifier != group {
			continue
		}
		for _, item := range g.LastTransactions {
			if item.OriginalTransactionID != ref || group != "" && g.SubscriptionGroupIdentifier != group {
				continue
			}
			tx, err := c.client.VerifyTransaction(item.SignedTransactionInfo)
			if err != nil || tx.OriginalTransactionID != ref || tx.IsUpgraded || group != "" && tx.SubscriptionGroupIdentifier != group {
				continue
			}
			status, ok := appleSubscriptionStatus(item.Status)
			if !ok {
				continue
			}
			candidate := appleStatusCandidate{tx: appleTransaction(tx), status: status}
			if item.SignedRenewalInfo != "" {
				renewal, err := c.client.VerifyRenewal(item.SignedRenewalInfo)
				if err != nil || renewal.OriginalTransactionID != ref {
					return domain.StoreSnapshot{}, domain.ErrPurchaseInvalid
				}
				candidate.renewal = appleRenewal(renewal)
			}
			candidates = append(candidates, candidate)
		}
	}
	if len(candidates) == 0 {
		return domain.StoreSnapshot{}, fmt.Errorf("billing: Apple returned no usable subscription status")
	}
	slices.SortFunc(candidates, compareAppleStatus)
	selected := candidates[0]
	observed := selected.tx.SignedDate
	if selected.renewal.SignedDate.After(observed) {
		observed = selected.renewal.SignedDate
	}
	return domain.StoreSnapshot{ChannelApp: selected.tx.ChannelApp, ChannelGroup: selected.tx.ChannelGroup,
		Ref: ref, ProductRef: selected.tx.ProductRef, Transaction: selected.tx, Renewal: selected.renewal,
		Status: selected.status, ObservedAt: observed}, nil
}

func compareAppleStatus(a, b appleStatusCandidate) int {
	aValid, bValid := a.status == domain.SubscriptionActive || a.status == domain.SubscriptionGrace,
		b.status == domain.SubscriptionActive || b.status == domain.SubscriptionGrace
	if aValid != bValid {
		if aValid {
			return -1
		}
		return 1
	}
	if aValid {
		var aEnd, bEnd time.Time
		if a.tx.ExpiresDate != nil {
			aEnd = *a.tx.ExpiresDate
		}
		if b.tx.ExpiresDate != nil {
			bEnd = *b.tx.ExpiresDate
		}
		if !aEnd.Equal(bEnd) {
			return bEnd.Compare(aEnd)
		}
	} else if !a.tx.PurchaseDate.Equal(b.tx.PurchaseDate) {
		return b.tx.PurchaseDate.Compare(a.tx.PurchaseDate)
	}
	if !a.tx.SignedDate.Equal(b.tx.SignedDate) {
		return b.tx.SignedDate.Compare(a.tx.SignedDate)
	}
	return strings.Compare(b.tx.TransactionID, a.tx.TransactionID)
}

func appleSubscriptionStatus(status int) (domain.SubscriptionStatus, bool) {
	switch status {
	case 1:
		return domain.SubscriptionActive, true
	case 2:
		return domain.SubscriptionExpired, true
	case 3:
		return domain.SubscriptionOnHold, true
	case 4:
		return domain.SubscriptionGrace, true
	case 5:
		return domain.SubscriptionRevoked, true
	}
	return "", false
}

func (c *appleChannel) History(ctx context.Context, ref, group, revision string) (domain.StoreHistoryPage, error) {
	if c.client == nil {
		return domain.StoreHistoryPage{}, domain.ErrChannelUnavailable
	}
	response, err := c.client.History(ctx, ref, group, revision)
	if errors.Is(err, appstore.ErrInvalidRevision) {
		return domain.StoreHistoryPage{}, domain.ErrInvalidHistoryRevision
	}
	if err != nil {
		return domain.StoreHistoryPage{}, err
	}
	page := domain.StoreHistoryPage{ExpectedRevision: revision, Revision: response.Revision, HasMore: response.HasMore,
		Transactions: []domain.StoreTransaction{}}
	for _, signed := range response.SignedTransactions {
		tx, err := c.client.VerifyTransaction(signed)
		if err != nil {
			return domain.StoreHistoryPage{}, err
		}
		if tx.OriginalTransactionID != ref || group != "" && tx.SubscriptionGroupIdentifier != group {
			continue
		}
		page.Transactions = append(page.Transactions, appleTransaction(tx))
	}
	return page, nil
}

func (c *appleChannel) ParseNotification(_ context.Context, raw domain.RawNotification) (*domain.Notification, error) {
	if c.client == nil {
		return nil, domain.ErrNotificationInvalid
	}
	n, err := c.client.ParseNotification(raw.Body)
	if err != nil {
		return nil, domain.ErrNotificationInvalid
	}
	out := &domain.Notification{NotificationID: n.NotificationUUID, Type: n.NotificationType}
	if n.Transaction != nil {
		tx := appleTransaction(*n.Transaction)
		out.TransactionID, out.OriginalTransactionID = tx.TransactionID, tx.OriginalTransactionID
		event := &domain.StoreEvent{Kind: n.NotificationType, Transaction: tx, ObservedAt: n.SignedAt(), NotificationID: n.NotificationUUID}
		if n.Renewal != nil {
			renewal := appleRenewal(*n.Renewal)
			event.Renewal = &renewal
		}
		out.StoreEvent = event
	}
	return out, nil
}

func (*appleChannel) Reply(_ domain.RawNotification, _ *domain.Notification, ok bool) domain.NotificationAck {
	if ok {
		return domain.NotificationAck{Status: http.StatusOK}
	}
	return domain.NotificationAck{Status: http.StatusInternalServerError}
}

func appleAmount(price int64, currencyCode string) (int64, string, bool) {
	if price <= 0 || currencyCode == "" {
		return 0, "", false
	}
	unit, err := currency.ParseISO(currencyCode)
	if err != nil || unit == currency.XXX {
		return 0, "", false
	}
	exponent, _ := currency.Standard.Rounding(unit)
	numerator, denominator := price, int64(1000)
	for range exponent {
		if numerator > math.MaxInt64/10 {
			return 0, "", false
		}
		numerator *= 10
	}
	if numerator%denominator != 0 {
		return 0, "", false
	}
	return numerator / denominator, currencyCode, true
}
