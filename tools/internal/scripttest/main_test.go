package scripttest

import (
	"os"
	"testing"

	"app.local/tools/internal/gittest"
)

// 测试会建 git 仓库并紧接着 clone、删除，关掉 git 的自动维护避免和后台进程竞争（见 gittest.DisableAutoMaintenance）。
func TestMain(m *testing.M) {
	gittest.DisableAutoMaintenance()
	os.Exit(m.Run())
}
