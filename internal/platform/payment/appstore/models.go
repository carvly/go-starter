// Package appstore 实现 App Store Server API、Server Notifications V2 和签名交易解析，不认识 billing 订单。
package appstore

import "time"

const (
	DefaultBaseURL        = "https://api.storekit.itunes.apple.com"
	EnvironmentProduction = "Production"
	EnvironmentSandbox    = "Sandbox"
)

type Transaction struct {
	TransactionID               string `json:"transactionId"`
	OriginalTransactionID       string `json:"originalTransactionId"`
	BundleID                    string `json:"bundleId"`
	ProductID                   string `json:"productId"`
	SubscriptionGroupIdentifier string `json:"subscriptionGroupIdentifier"`
	PurchaseDate                int64  `json:"purchaseDate"`
	ExpiresDate                 int64  `json:"expiresDate,omitempty"`
	RevocationDate              int64  `json:"revocationDate,omitempty"`
	SignedDate                  int64  `json:"signedDate"`
	Type                        string `json:"type"`
	AppAccountToken             string `json:"appAccountToken,omitempty"`
	InAppOwnershipType          string `json:"inAppOwnershipType"`
	Environment                 string `json:"environment"`
	Price                       int64  `json:"price,omitempty"`
	Currency                    string `json:"currency,omitempty"`
	IsUpgraded                  bool   `json:"isUpgraded,omitempty"`
}

func (t Transaction) PurchasedAt() time.Time { return time.UnixMilli(t.PurchaseDate) }
func (t Transaction) SignedAt() time.Time    { return time.UnixMilli(t.SignedDate) }
func (t Transaction) ExpiresAt() *time.Time  { return milliTime(t.ExpiresDate) }
func (t Transaction) RevokedAt() *time.Time  { return milliTime(t.RevocationDate) }

func milliTime(v int64) *time.Time {
	if v <= 0 {
		return nil
	}
	t := time.UnixMilli(v)
	return &t
}

type RenewalInfo struct {
	OriginalTransactionID  string `json:"originalTransactionId"`
	AutoRenewProductID     string `json:"autoRenewProductId"`
	ProductID              string `json:"productId"`
	AutoRenewStatus        int    `json:"autoRenewStatus"`
	Environment            string `json:"environment"`
	SignedDate             int64  `json:"signedDate"`
	GracePeriodExpiresDate int64  `json:"gracePeriodExpiresDate,omitempty"`
}

func (r RenewalInfo) SignedAt() time.Time    { return time.UnixMilli(r.SignedDate) }
func (r RenewalInfo) GraceUntil() *time.Time { return milliTime(r.GracePeriodExpiresDate) }

type LastTransaction struct {
	Status                int    `json:"status"`
	OriginalTransactionID string `json:"originalTransactionId"`
	SignedTransactionInfo string `json:"signedTransactionInfo"`
	SignedRenewalInfo     string `json:"signedRenewalInfo"`
}

type SubscriptionGroup struct {
	SubscriptionGroupIdentifier string            `json:"subscriptionGroupIdentifier"`
	LastTransactions            []LastTransaction `json:"lastTransactions"`
}

type StatusResponse struct {
	Environment string              `json:"environment"`
	BundleID    string              `json:"bundleId"`
	AppAppleID  int64               `json:"appAppleId,omitempty"`
	Data        []SubscriptionGroup `json:"data"`
}

type HistoryResponse struct {
	Revision           string   `json:"revision"`
	HasMore            bool     `json:"hasMore"`
	BundleID           string   `json:"bundleId"`
	AppAppleID         int64    `json:"appAppleId,omitempty"`
	Environment        string   `json:"environment"`
	SignedTransactions []string `json:"signedTransactions"`
}

type NotificationData struct {
	AppAppleID        int64  `json:"appAppleId,omitempty"`
	BundleID          string `json:"bundleId"`
	Environment       string `json:"environment"`
	SignedTransaction string `json:"signedTransaction"`
	SignedRenewalInfo string `json:"signedRenewalInfo"`
}

type NotificationSummary struct {
	AppAppleID  int64  `json:"appAppleId,omitempty"`
	BundleID    string `json:"bundleId"`
	Environment string `json:"environment"`
}

type Notification struct {
	NotificationType string               `json:"notificationType"`
	Subtype          string               `json:"subtype"`
	NotificationUUID string               `json:"notificationUUID"`
	Data             *NotificationData    `json:"data,omitempty"`
	Summary          *NotificationSummary `json:"summary,omitempty"`
	SignedDate       int64                `json:"signedDate"`
	Version          string               `json:"version"`
	Transaction      *Transaction         `json:"-"`
	Renewal          *RenewalInfo         `json:"-"`
}

func (n Notification) SignedAt() time.Time { return time.UnixMilli(n.SignedDate) }
