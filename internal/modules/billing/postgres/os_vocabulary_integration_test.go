//go:build integration

package postgres_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"app.local/internal/modules/billing/domain"
)

// upgradeSQL 取 starter-changelog.md 里某个版本段的第一段 sql 代码块：升级说明里要业务项目手工执行的 SQL 直接拿来跑，
// 文档和测试只有一份。
func upgradeSQL(t *testing.T, version string) string {
	t.Helper()
	raw, err := os.ReadFile("../../../../starter-changelog.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	start := strings.Index(text, "\n## "+version+" ")
	if start < 0 {
		t.Fatalf("changelog 里没有 %s 的版本段", version)
	}
	section := text[start+1:]
	if end := strings.Index(section, "\n## "); end >= 0 {
		section = section[:end]
	}
	_, block, ok := strings.Cut(section, "```sql\n")
	if !ok {
		t.Fatalf("%s 的版本段里没有 sql 代码块", version)
	}
	block, _, _ = strings.Cut(block, "```")
	return block
}

// v0.14.0 的升级 SQL 把上架项可见范围、优惠条件里的 ohos 换成统一词表的 harmonyos，其它值和顺序不变，重复执行无副作用。
func TestUpgradeSQL_OSVocabulary(t *testing.T) {
	e := newPGService(t)
	ctx := t.Context()
	l := e.sell(t, proCard(), 5800)
	p := e.promotion(t, domain.Promotion{Name: "鸿蒙专享", ProductIDs: []string{l.ProductID},
		Discount: domain.Discount{Type: domain.DiscountPercent, Percent: 50}})
	db := e.h.Resolve(ctx)
	// 旧版本存下的值：现在的校验不接受 ohos，只能直接写库。
	if _, err := db.Exec(ctx, `UPDATE product_listings SET audience = '{"platforms":["wechat-miniprogram"],"os":["ios","ohos","android"]}' WHERE id = $1`, l.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE promotions SET conditions = '{"os":["ohos"],"min_level":1}' WHERE id = $1`, p.ID); err != nil {
		t.Fatal(err)
	}
	sql := upgradeSQL(t, "v0.14.0")
	for range 2 {
		if _, err := db.Exec(ctx, sql); err != nil {
			t.Fatalf("升级 SQL：%v", err)
		}
	}
	got, err := e.svc.GetListing(ctx, l.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ios", "harmonyos", "android"}; !slices.Equal(got.Audience.OS, want) || !slices.Equal(got.Audience.Platforms, []string{"wechat-miniprogram"}) {
		t.Errorf("上架项可见范围 = %+v, want os %v、端不变", got.Audience, want)
	}
	gotP, err := e.svc.GetPromotion(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gotP.Conditions.OS, []string{"harmonyos"}) || gotP.Conditions.MinLevel != 1 {
		t.Errorf("优惠条件 = %+v, want os [harmonyos]、级别不变", gotP.Conditions)
	}
}
