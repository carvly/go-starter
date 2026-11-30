package app

import (
	"testing"
	"time"
	"uuid"

	billingdomain "app.local/internal/modules/billing/domain"
	billingtest "app.local/internal/modules/billing/domain/domaintest"
)

// 有没用完的充值余额时注销要用户确认放弃；周期额度、加油包不算。
func TestUserBilling_DeletionBlockers(t *testing.T) {
	store := billingtest.NewStore()
	d := store.Deps()
	d.Config = billingdomain.Config{Location: time.UTC}
	a := userBilling{billingdomain.NewService(d)}
	user := uuid.NewV7().String()
	bucket := func(kind billingdomain.BucketKind, key string, n int64) {
		if _, err := store.InsertBucket(t.Context(), &billingdomain.Bucket{
			ID: uuid.NewV7().String(), UserID: user, Key: key, Kind: kind, SourceType: billingdomain.SourceOrder, SourceID: uuid.NewV7().String(),
			Granted: n, Remaining: n, StartsAt: time.Now().Add(-time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}
	bucket(billingdomain.BucketAddon, "credits", 500)
	if bs, err := a.DeletionBlockers(t.Context(), user); err != nil || len(bs) != 0 {
		t.Fatalf("没有充值余额：%+v %v", bs, err)
	}
	bucket(billingdomain.BucketTopup, "credits", 1200)
	bucket(billingdomain.BucketTopup, "audio", 30)
	bs, err := a.DeletionBlockers(t.Context(), user)
	if err != nil || len(bs) != 1 {
		t.Fatalf("%+v %v", bs, err)
	}
	if b := bs[0]; b.Code != deletionTopupBalance || !b.Acknowledgeable || b.Message != "你还有未用完的充值余额（audio 30、credits 1200），注销后作废，不能退回" {
		t.Fatalf("%+v", b)
	}
}
