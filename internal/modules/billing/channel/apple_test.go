package channel

import (
	"slices"
	"testing"
	"time"

	"app.local/internal/modules/billing/domain"
)

func TestAppleStatusSelection(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	soon, later := at.AddDate(0, 1, 0), at.AddDate(0, 2, 0)
	candidates := []appleStatusCandidate{
		{tx: domain.StoreTransaction{TransactionID: "expired", PurchaseDate: at.Add(time.Hour), SignedDate: at.Add(time.Hour)}, status: domain.SubscriptionExpired},
		{tx: domain.StoreTransaction{TransactionID: "active-soon", ExpiresDate: &soon, SignedDate: at}, status: domain.SubscriptionActive},
		{tx: domain.StoreTransaction{TransactionID: "active-later", ExpiresDate: &later, SignedDate: at}, status: domain.SubscriptionActive},
	}
	slices.SortFunc(candidates, compareAppleStatus)
	if candidates[0].tx.TransactionID != "active-later" {
		t.Fatalf("不能取数组第一项或让终态覆盖有效项：%+v", candidates[0])
	}
}

func TestAppleAmountUsesExactCurrencyExponent(t *testing.T) {
	for _, test := range []struct {
		price    int64
		currency string
		amount   int64
		known    bool
	}{
		{58000, "CNY", 5800, true},
		{58000, "USD", 5800, true},
		{500000, "JPY", 500, true},
		{12345, "KWD", 12345, true},
		{1234, "CLF", 12340, true},
		{1, "CNY", 0, false},
		{1, "JPY", 0, false},
		{0, "CNY", 0, false},
		{58000, "XXX", 0, false},
		{58000, "ZZZ", 0, false},
	} {
		amount, _, known := appleAmount(test.price, test.currency)
		if amount != test.amount || known != test.known {
			t.Errorf("appleAmount(%d, %s) = %d, %v；want %d, %v", test.price, test.currency, amount, known, test.amount, test.known)
		}
	}
}
