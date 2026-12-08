package domaintest_test

import (
	"testing"

	"app.local/internal/kit/uow"
	"app.local/internal/kit/uow/uowtest"
	"app.local/internal/modules/file/domain"
	"app.local/internal/modules/file/domain/domaintest"
)

func TestFakeRepository_Contract(t *testing.T) {
	domaintest.RunRepositoryContract(t, func(*testing.T) (domain.Repository, uow.UnitOfWork) {
		return domaintest.NewRepository(domaintest.NewClock()), uowtest.Immediate{}
	})
}

func TestFakeCounters_Contract(t *testing.T) {
	domaintest.RunCounterContract(t, func(*testing.T) (domain.CounterRepository, uow.UnitOfWork) {
		return domaintest.NewCounters(domaintest.NewClock()), uowtest.Immediate{}
	})
}

func TestFakeOwners_Contract(t *testing.T) {
	domaintest.RunOwnerDirectoryContract(t, func(*testing.T) (domain.OwnerDirectory, string, string) {
		return domaintest.Owners{Live: map[string]bool{"live": true}}, "live", "gone"
	})
}
