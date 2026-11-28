package domaintest_test

import (
	"testing"

	"app.local/internal/modules/billing/domain"
	"app.local/internal/modules/billing/domain/domaintest"
)

func TestFakeStores_Contract(t *testing.T) {
	domaintest.RunContract(t, func(*testing.T) domaintest.Stores { return domaintest.FakeStores() })
}

func TestUsers_UserDirectoryContract(t *testing.T) {
	domaintest.RunUserDirectoryContract(t, func(*testing.T) (domain.UserDirectory, string, string) {
		active := "01900000-0000-7000-8000-0000000000a1"
		return domaintest.Users{Live: map[string]bool{active: true}}, active, "01900000-0000-7000-8000-0000000000d1"
	})
}
