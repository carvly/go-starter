package main

import (
	"os"
	"strings"
	"testing"
)

func TestReleaseMessage_FromIntro(t *testing.T) {
	changelog := `# starter 更新日志

## v0.3.0 — 2026-12-13

前台登录可选：用户可以不登录先使用，
同一个接口没登录给通用内容。

### 新增

- x

## v0.2.0 — 2026-12-01

### 修复
`
	got, err := releaseMessage(changelog, "v0.3.0")
	if err != nil || got != "v0.3.0：前台登录可选（见 starter-changelog.md）" {
		t.Fatalf("= %q, %v", got, err)
	}
	// 导语没有冒号时取到第一个句号。
	got, err = releaseMessage(strings.Replace(changelog, "前台登录可选：用户可以不登录先使用，", "修复会员页签的加载。其余不变，", 1), "v0.3.0")
	if err != nil || got != "v0.3.0：修复会员页签的加载（见 starter-changelog.md）" {
		t.Fatalf("没有冒号 = %q, %v", got, err)
	}
}

func TestReleaseMessage_RejectsEachMistake(t *testing.T) {
	ok := "## v0.3.0 — 2026-12-13\n\n主题：展开。\n\n### 新增\n\n## v0.2.0 — 2026-12-01\n"
	for name, tc := range map[string]struct{ changelog, version, want string }{
		"版本号不合法":   {ok, "0.3.0", "不是 vX.Y.Z"},
		"不是最新的版本段": {ok, "v0.2.0", "最新的版本段是 v0.3.0"},
		"没有这个版本":   {"# x\n", "v0.3.0", "没有 ## v0.3.0"},
		"还写着未发布":   {strings.Replace(ok, "2026-12-13", "未发布", 1), "v0.3.0", "YYYY-MM-DD"},
		"日期不合法":    {strings.Replace(ok, "2026-12-13", "2026-13-40", 1), "v0.3.0", "日期不合法"},
		"没有导语":     {strings.Replace(ok, "主题：展开。\n\n", "", 1), "v0.3.0", "缺少导语"},
		"主题太长":     {strings.Replace(ok, "主题：", strings.Repeat("长", 61)+"：", 1), "v0.3.0", "超过 60"},
	} {
		if _, err := releaseMessage(tc.changelog, tc.version); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want 含 %q", name, err, tc.want)
		}
	}
}

// 仓库里最新的版本段要能推出 tag 说明：发版前就能发现导语缺失。
func TestReleaseMessage_RepositoryChangelog(t *testing.T) {
	data, err := os.ReadFile("../../starter-changelog.md")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if m := versionHeadingRe.FindStringSubmatch(line); m != nil {
			if releaseHeadingRe.MatchString(line) {
				if _, err := releaseMessage(string(data), m[1]); err != nil {
					t.Error(err)
				}
			}
			return
		}
	}
}

func TestRunRelease_TagsMainWithMessage(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := gitOutput(root, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "t@example.com")
	git("config", "user.name", "t")
	changelog := "# x\n\n## v0.3.0 — 2026-12-13\n\n前台登录可选：展开。\n"
	if err := os.WriteFile(root+"/starter-changelog.md", []byte(changelog), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-qm", "docs: starter v0.3.0 发版说明")

	if err := runRelease([]string{"-root", root, "-version", "v0.3.0"}); err != nil {
		t.Fatal(err)
	}
	if got := git("tag", "-l", "--format=%(objecttype) %(contents:subject)", "v0.3.0"); got != "tag v0.3.0：前台登录可选（见 starter-changelog.md）" {
		t.Errorf("tag = %q", got)
	}
	if err := runRelease([]string{"-root", root, "-version", "v0.3.0"}); err == nil || !strings.Contains(err.Error(), "已经存在") {
		t.Errorf("重复打 tag: %v", err)
	}
	git("switch", "-qc", "feature")
	if err := runRelease([]string{"-root", root, "-version", "v0.3.0"}); err == nil || !strings.Contains(err.Error(), "main") {
		t.Errorf("不在 main 上: %v", err)
	}
}
