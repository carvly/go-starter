package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMergeTargetReturnsNonConflictFailure(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	git := filepath.Join(bin, "git")
	if err := os.WriteFile(git, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := mergeTarget(root, "v0.2.0", filepath.Join(root, ".git", "MERGE_HEAD")); err == nil {
		t.Fatal("merge failure without MERGE_HEAD should stop")
	}
}

func TestMergeTargetAllowsConflictRecovery(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	git := filepath.Join(bin, "git")
	if err := os.WriteFile(git, []byte("#!/bin/sh\nmkdir -p .git\ntouch .git/MERGE_HEAD\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := mergeTarget(root, "v0.2.0", filepath.Join(root, ".git", "MERGE_HEAD")); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeRejectsDifferentTarget(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	statePath, err := gitPath(root, "starter-upgrade/state.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := saveUpgradeState(statePath, upgradeState{Target: "v0.1.0", Stage: "merge"}); err != nil {
		t.Fatal(err)
	}
	err = upgrade(upgradeOptions{version: "v0.2.0", projectRoot: root, targetRoot: root})
	if err == nil || !strings.Contains(err.Error(), "unfinished target v0.1.0") {
		t.Fatalf("different target should be rejected, got %v", err)
	}
}

// 合并之前停下（drift）时还没动工作区，可以换成另一个目标重新开始。
func TestUpgradeRestartsWithDifferentTargetBeforeMerge(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"commit", "-q", "--allow-empty", "-m", "starter v0.1.0"}, {"tag", "v0.1.0"},
		{"commit", "-q", "--allow-empty", "-m", "starter v0.2.0"}, {"tag", "v0.2.0"},
		{"reset", "-q", "--hard", "v0.1.0"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.email=t@e", "-c", "user.name=t"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	statePath, err := gitPath(root, "starter-upgrade/state.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := saveUpgradeState(statePath, upgradeState{Target: "v0.1.9", Base: "v0.1.0", Stage: "drift", Pending: pointDrift}); err != nil {
		t.Fatal(err)
	}
	// 测试仓库没有 starter-changelog.md，读到它时失败；此前状态已经换成新目标。
	err = upgrade(upgradeOptions{version: "v0.2.0", projectRoot: root, targetRoot: root})
	if err == nil || strings.Contains(err.Error(), "unfinished target") {
		t.Fatalf("合并前换目标应重新开始，got %v", err)
	}
	state, err := loadUpgradeState(statePath)
	if err != nil || state.Target != "v0.2.0" || state.Stage != "precheck" || state.Pending != "" {
		t.Fatalf("state = %+v, %v，期望以 v0.2.0 重新开始", state, err)
	}
}

// 项目根是 git worktree 时 .git 是文件，状态和 MERGE_HEAD 的路径要经 git rev-parse --git-path 取。
func TestGitPathInWorktree(t *testing.T) {
	root := t.TempDir()
	main := filepath.Join(root, "main")
	for _, args := range [][]string{{"init", "-q", main}, {"-C", main, "-c", "user.email=t@e", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "base"}, {"-C", main, "worktree", "add", "-q", filepath.Join(root, "wt")}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	p, err := gitPath(filepath.Join(root, "wt"), "starter-upgrade/state.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := saveUpgradeState(p, upgradeState{Target: "v1"}); err != nil {
		t.Fatalf("worktree 里保存状态失败：%v（路径 %s）", err, p)
	}
}

// 业务项目自己的 tag（v1.0.0）不是 starter 目标版本的祖先，不能被当成升级基线；否则升级说明整段被跳过。
func TestUpgradeBaseIgnoresProjectTags(t *testing.T) {
	root := t.TempDir()
	g := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.email=t@e", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	g("init", "-q")
	g("commit", "-q", "--allow-empty", "-m", "starter v0.1.0")
	g("tag", "v0.1.0")
	g("checkout", "-q", "-b", "starter")
	g("commit", "-q", "--allow-empty", "-m", "starter v0.2.0")
	g("tag", "v0.2.0")
	g("checkout", "-q", "-")
	g("commit", "-q", "--allow-empty", "-m", "project release")
	g("tag", "v1.0.0")
	base, _, err := upgradeBase(root, "v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if base != "v0.1.0" {
		t.Fatalf("base = %q, want v0.1.0（项目自己的 v1.0.0 不是目标版本的祖先）", base)
	}
}

// 项目快进合并过 v0.1.0 之后、还没发版的 starter 提交：升级说明从 v0.1.0 之后算，漂移要从项目已包含的那个 starter 提交算，
// 否则 starter 自己在 v0.1.0 之后的改动会被当成项目改过 starter 文件。
func TestUpgradeBaseCommitIncludesUntaggedStarterCommits(t *testing.T) {
	root := t.TempDir()
	g := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.email=t@e", "-c", "user.name=t"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	g("init", "-q")
	g("commit", "-q", "--allow-empty", "-m", "starter v0.1.0")
	g("tag", "v0.1.0")
	g("commit", "-q", "--allow-empty", "-m", "starter fix after v0.1.0")
	merged := g("rev-parse", "HEAD")
	g("checkout", "-q", "-b", "starter")
	g("commit", "-q", "--allow-empty", "-m", "starter v0.2.0")
	g("tag", "v0.2.0")
	g("checkout", "-q", "-")
	g("commit", "-q", "--allow-empty", "-m", "project work")
	version, commit, err := upgradeBase(root, "v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if version != "v0.1.0" || commit != merged {
		t.Fatalf("upgradeBase = %q, %q，期望 v0.1.0 和已合并的 starter 提交 %s", version, commit, merged)
	}
}

// 漂移只报"合并会丢项目改动"的文件：项目已经提前同步成目标版本内容的（如上游修复），不算漂移；
// 和目标版本不同的改动照样报出。
func TestStarterFileDriftIgnoresFilesMatchingTarget(t *testing.T) {
	root := t.TempDir()
	g := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.email=t@e", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g("init", "-q")
	write("starter-shared.txt", "shared.txt\n")
	write("shared.txt", "old\n")
	write("synced.txt", "old\n")
	write("custom.txt", "old\n")
	g("add", "-A")
	g("commit", "-qm", "base")
	g("tag", "v0.1.0")
	g("checkout", "-q", "-b", "starter")
	write("synced.txt", "fixed upstream\n")
	g("commit", "-qam", "starter fix")
	g("tag", "v0.2.0")
	g("checkout", "-q", "-")
	write("synced.txt", "fixed upstream\n") // 提前同步了上游修复
	write("custom.txt", "project only\n")   // 项目自己的改动
	g("commit", "-qam", "project")

	drift, err := starterFileDrift(upgradeOptions{version: "v0.2.0", projectRoot: root, targetRoot: root}, "v0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(drift, ",") != "custom.txt" {
		t.Fatalf("drift = %v, want [custom.txt]（synced.txt 已与目标版本相同，合并不会丢东西）", drift)
	}
}

// 目标版本新增的模块，项目可以在升级前就写进 starter-removed.yaml 表示不要它（重放阶段删掉，不会建表）。漂移检查在
// 基线上计算，基线还没有这个模块，不能把它当成"不存在的模块"报错。
func TestStarterFileDriftAcceptsRemovalOfModuleNewInTarget(t *testing.T) {
	root := t.TempDir()
	g := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.email=t@e", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g("init", "-q")
	write("starter-shared.txt", "internal/app/modules.go\napi/openapi.yaml\n")
	write("api/openapi.yaml", "openapi: 3.2.0\npaths: {}\n")
	write("internal/app/modules.go", "package app\nfunc build() {\n\talphaM := alpha.New()\n}\n")
	write("internal/modules/alpha/module.go", "package alpha\n")
	write("internal/modules/alpha/module.yaml", "web_paths: []\n")
	g("add", "-A")
	g("commit", "-qm", "base")
	g("tag", "v0.1.0")
	g("checkout", "-q", "-b", "starter")
	write("internal/app/modules.go", "package app\nfunc build() {\n\talphaM := alpha.New()\n\tbetaM := beta.New(alphaM)\n}\n")
	write("internal/modules/beta/module.go", "package beta\n")
	write("internal/modules/beta/module.yaml", "web_paths: []\n")
	g("add", "-A")
	g("commit", "-qm", "starter adds beta")
	g("tag", "v0.2.0")
	g("checkout", "-q", "-")
	write("starter-removed.yaml", "removed_modules: [beta]\n")
	g("add", "-A")
	g("commit", "-qm", "project does not want beta")

	drift, err := starterFileDrift(upgradeOptions{version: "v0.2.0", projectRoot: root, targetRoot: root}, "v0.1.0")
	if err != nil {
		t.Fatalf("预先声明删除目标版本新增的模块：%v", err)
	}
	if len(drift) != 0 {
		t.Fatalf("drift = %v, want none", drift)
	}
}

// 共享清单取目标版本的：基线没有这份清单（从旧的登记方式升级上来）也能算；项目改过的共享文件不算漂移，三方合并。
func TestStarterFileDriftUsesTargetSharedList(t *testing.T) {
	root := t.TempDir()
	g := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.email=t@e", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	g("init", "-q")
	writeFiles(t, root, map[string]string{"go.mod": "module app.local\n", "deploy/render.sh": "old\n"})
	g("add", "-A")
	g("commit", "-qm", "base")
	g("tag", "v0.1.0")
	g("checkout", "-q", "-b", "starter")
	writeFiles(t, root, map[string]string{"starter-shared.txt": "go.mod\n", "deploy/render.sh": "new\n"})
	g("add", "-A")
	g("commit", "-qm", "starter")
	g("tag", "v0.2.0")
	g("checkout", "-q", "-")
	writeFiles(t, root, map[string]string{"go.mod": "module app.local\n\nrequire example.com/x v1.0.0\n", "deploy/render.sh": "project\n"})
	g("commit", "-qam", "project")

	drift, err := starterFileDrift(upgradeOptions{version: "v0.2.0", projectRoot: root, targetRoot: root}, "v0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(drift, ",") != "deploy/render.sh" {
		t.Fatalf("drift = %v, want [deploy/render.sh]（go.mod 在目标版本的共享清单里，三方合并）", drift)
	}
}

// 目标版本新增的 starter 文件，项目已经有一份不同内容的同路径文件时，合并会用 starter 版本覆盖它：要在漂移阶段停下，
// 不能静默覆盖。内容和目标版本相同的不算。
func TestStarterFileDriftReportsProjectFileCollidingWithNewStarterFile(t *testing.T) {
	root := t.TempDir()
	g := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.email=t@e", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	g("init", "-q")
	writeFiles(t, root, map[string]string{"starter-shared.txt": "go.mod\n", "go.mod": "module app.local\n"})
	g("add", "-A")
	g("commit", "-qm", "base")
	g("tag", "v0.1.0")
	g("checkout", "-q", "-b", "starter")
	writeFiles(t, root, map[string]string{"internal/platform/feature/flag.go": "package feature\n", "internal/platform/same/x.go": "package same\n"})
	g("add", "-A")
	g("commit", "-qm", "starter adds files")
	g("tag", "v0.2.0")
	g("checkout", "-q", "-")
	writeFiles(t, root, map[string]string{"internal/platform/feature/flag.go": "package feature // project\n", "internal/platform/same/x.go": "package same\n"})
	g("add", "-A")
	g("commit", "-qm", "project adds files")

	drift, err := starterFileDrift(upgradeOptions{version: "v0.2.0", projectRoot: root, targetRoot: root}, "v0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(drift, ",") != "internal/platform/feature/flag.go" {
		t.Fatalf("drift = %v, want [internal/platform/feature/flag.go]", drift)
	}
}

// 项目把 starter 文件改名（改名后内容略有变化，git 默认会识别成改名）、改了中文或带空格路径的 starter 文件，都要按原路径
// 报出；仓库用 git 默认的 core.quotePath=true，不受本机配置影响。
func TestStarterFileDriftReportsRenamedAndNonASCIIPaths(t *testing.T) {
	root := t.TempDir()
	g := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.email=t@e", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	body := strings.Repeat("line\n", 20)
	g("init", "-q")
	g("config", "core.quotePath", "true")
	writeFiles(t, root, map[string]string{"starter-shared.txt": "go.mod\n", "go.mod": "module app.local\n", "docs/old.md": body, "docs/说明.md": "old\n", "docs/my notes.md": "old\n"})
	g("add", "-A")
	g("commit", "-qm", "base")
	g("tag", "v0.1.0")
	g("checkout", "-q", "-b", "starter")
	writeFiles(t, root, map[string]string{"docs/说明.md": "upstream\n", "docs/my notes.md": "upstream\n"})
	g("commit", "-qam", "starter")
	g("tag", "v0.2.0")
	g("checkout", "-q", "-")
	g("mv", "docs/old.md", "docs/new.md")
	writeFiles(t, root, map[string]string{"docs/new.md": body + "project\n", "docs/说明.md": "project\n", "docs/my notes.md": "project\n"})
	g("add", "-A")
	g("commit", "-qm", "project")

	drift, err := starterFileDrift(upgradeOptions{version: "v0.2.0", projectRoot: root, targetRoot: root}, "v0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(drift)
	if got := strings.Join(drift, ","); got != "docs/my notes.md,docs/old.md,docs/说明.md" {
		t.Fatalf("drift = %q, want [docs/my notes.md docs/old.md docs/说明.md]", drift)
	}
}
