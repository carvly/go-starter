package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// releaseHeadingRe 是发版时版本标题必须的写法：## vX.Y.Z — YYYY-MM-DD。
var releaseHeadingRe = regexp.MustCompile(`^## (v\d+\.\d+\.\d+) — (\d{4}-\d{2}-\d{2})\s*$`)

// releaseSubjectMaxRunes 是 tag 说明里主题的长度上限：主题是一句话，不是导语全文。
const releaseSubjectMaxRunes = 60

// releaseMessage 从 starter-changelog.md 推出 version 的 tag 说明"vX.Y.Z：<主题>（见 starter-changelog.md）"，tag 说明和
// 发版说明只有 changelog 这一处事实来源。要求：version 是最新（第一个）版本段，标题写了发版日期；标题下有一段导语，第一句
// 以"<主题>："开头（没有冒号时取到第一个句号）。
func releaseMessage(changelog, version string) (string, error) {
	if _, ok := parseVersion(version); !ok {
		return "", fmt.Errorf("版本号 %q 不是 vX.Y.Z", version)
	}
	lines := strings.Split(changelog, "\n")
	start := -1
	for i, line := range lines {
		m := versionHeadingRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if m[1] != version {
			return "", fmt.Errorf("starter-changelog.md 最新的版本段是 %s，不是 %s：先在最上面写 ## %s — <发版日期> 的发版说明", m[1], version, version)
		}
		hm := releaseHeadingRe.FindStringSubmatch(line)
		if hm == nil {
			return "", fmt.Errorf("starter-changelog.md 的标题 %q 要写成 ## %s — YYYY-MM-DD（发版日期，不是\"未发布\"）", line, version)
		}
		if _, err := time.Parse(time.DateOnly, hm[2]); err != nil {
			return "", fmt.Errorf("starter-changelog.md 的标题 %q 的日期不合法：%w", line, err)
		}
		start = i + 1
		break
	}
	if start < 0 {
		return "", fmt.Errorf("starter-changelog.md 里没有 ## %s — <发版日期> 的版本段", version)
	}
	var intro []string
	for _, line := range lines[start:] {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "#") {
			break
		}
		if t == "" {
			if len(intro) > 0 {
				break
			}
			continue
		}
		intro = append(intro, t)
	}
	text := strings.Join(intro, "")
	subject, _, found := strings.Cut(text, "：")
	if !found {
		subject, _, _ = strings.Cut(text, "。")
	}
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return "", fmt.Errorf("starter-changelog.md 的 %s 下面缺少导语：在版本标题和第一个 ### 之间写一段，第一句以\"<主题>：\"开头"+
			"（如\"前台登录可选：……\"），主题就是 tag 说明", version)
	}
	if n := len([]rune(subject)); n > releaseSubjectMaxRunes {
		return "", fmt.Errorf("starter-changelog.md 的 %s 导语的主题有 %d 个字，超过 %d：第一句改成\"<一句话主题>：<展开>\"", version, n, releaseSubjectMaxRunes)
	}
	return version + "：" + subject + "（见 starter-changelog.md）", nil
}

// runRelease 给 starter 打发版 tag（make release VERSION=vX.Y.Z）：检查在 main 上、工作区干净、tag 不存在，tag 说明由
// releaseMessage 从 changelog 推出，打附注 tag。不推送：发版前 starter 和示例项目都要通过 CI（docs/agents/upgrade.md）。
func runRelease(args []string) error {
	flags := flag.NewFlagSet("release", flag.ContinueOnError)
	root := flags.String("root", ".", "repository root")
	version := flags.String("version", "", "release version, vX.Y.Z")
	if err := flags.Parse(args); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(*root, "starter-changelog.md"))
	if err != nil {
		return err
	}
	msg, err := releaseMessage(string(data), *version)
	if err != nil {
		return err
	}
	branch, err := gitOutput(*root, "branch", "--show-current")
	if err != nil {
		return err
	}
	if branch != "main" {
		return fmt.Errorf("当前在分支 %q：starter 的 tag 打在 main 上，先合并到 main", branch)
	}
	if status, err := gitOutput(*root, "status", "--porcelain"); err != nil {
		return err
	} else if status != "" {
		return errors.New("工作区有未提交的改动：发版说明（starter-changelog.md）和代码都先提交")
	}
	if _, err := gitOutput(*root, "rev-parse", "--verify", "--quiet", "refs/tags/"+*version); err == nil {
		return fmt.Errorf("tag %s 已经存在", *version)
	}
	if _, err := gitOutput(*root, "tag", "-a", *version, "-m", msg); err != nil {
		return err
	}
	fmt.Printf("已打 tag %s：%s\n确认 starter 和示例项目的 CI 都通过后推送：git push origin main %s\n", *version, msg, *version)
	return nil
}
