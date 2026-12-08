package domaintest

import (
	"testing"
	"uuid"

	"app.local/internal/modules/file/domain"
)

// RunOwnerDirectoryContract 是 domain.OwnerDirectory 的契约：只有仍然存在且没有注销的用户算数。fake 和组合根的适配器
// 跑同一套用例。
func RunOwnerDirectoryContract(t *testing.T, setup func(t *testing.T) (dir domain.OwnerDirectory, active, deleted string)) {
	dir, active, deleted := setup(t)
	got, err := dir.LiveUsers(t.Context(), []string{active, deleted, uuid.NewV7().String()})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[active] {
		t.Fatalf("LiveUsers = %v，只有仍然存在且没有注销的用户算数", got)
	}
	if empty, err := dir.LiveUsers(t.Context(), nil); err != nil || len(empty) != 0 {
		t.Fatalf("空列表 LiveUsers = %v %v", empty, err)
	}
}
