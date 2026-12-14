package gittest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 关掉自动维护后，commit 不再启动后台维护，松散对象原样留在仓库里，clone --no-hardlinks 能完整复制；调用方已有的
// GIT_CONFIG_* 项保留。
func TestDisableAutoMaintenance(t *testing.T) {
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "user.name")
	t.Setenv("GIT_CONFIG_VALUE_0", "kept")
	DisableAutoMaintenance()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	trace := run(t, dir, nil, "init", "-q")
	trace += run(t, dir, nil, "add", "-A")
	trace += run(t, dir, []string{"GIT_TRACE=1"}, "-c", "user.email=t@e", "commit", "-qm", "base")
	if strings.Contains(trace, "maintenance run") {
		t.Errorf("commit 仍然启动了自动维护：\n%s", trace)
	}
	for key, want := range map[string]string{"maintenance.auto": "false", "gc.auto": "0", "user.name": "kept"} {
		if got := strings.TrimSpace(run(t, dir, nil, "config", "--get", key)); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func run(t *testing.T, dir string, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}
