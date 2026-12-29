package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"app.local/tools/modinfo"
)

// upgradeState 保存在项目的 git 目录里（starter-upgrade/state.json），中断后用同一版本续跑。
type upgradeState struct {
	Target string `json:"target"`
	// Base 是已合并的最新 starter 版本（tag），决定显示哪些版本的升级说明；BaseCommit 是项目已经包含的最新 starter 提交，
	// 漂移按它比较。项目合并过 tag 之后、还没发版的 starter 提交（快进合并 starter/main）时，两者不同。
	Base       string `json:"base"`
	BaseCommit string `json:"base_commit,omitempty"`
	Stage      string `json:"stage"`
	// Pending 是停下等待人工确认的点；--continue 只确认它这一个。
	Pending   string   `json:"pending,omitempty"`
	Confirmed []string `json:"confirmed,omitempty"`
}

// 停点。前三个对应 starter-changelog.md 升级说明里的同名小节，drift 是检测到项目改过 starter 文件，这四个要
// CONTINUE=1 确认；conflict 是合并留下了需要人工解决的冲突，是否解决看 git 状态，不需要确认。
const (
	pointPrecheck      = "合并前"
	pointDrift         = "drift"
	pointConflict      = "conflict"
	pointBeforeMigrate = "合并后迁移前"
	pointAfterMigrate  = "迁移后"
)

// statusPrefix 开头的一行是给脚本和 Agent 读的结果：停下等待处理或已完成都以 0 退出（make 会把非 0 退出码
// 统一改成 2，传不出区别），故障以非 0 退出且不打印这一行。
const statusPrefix = "starter-upgrade-status:"

type upgradeOptions struct {
	version     string
	continueRun bool
	projectRoot string
	targetRoot  string
	// skipModuleCheck 跳过校验阶段的模块删除演练：它的耗时随模块数增长，提交后 CI 的 modules.yml 会跑同样的演练。
	skipModuleCheck bool
}

func runUpgrade(args []string) error {
	flags := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	version := flags.String("version", "", "target version")
	continueRun := flags.Bool("continue", false, "continue after manual steps")
	projectRoot := flags.String("project-root", ".", "project root")
	targetRoot := flags.String("target-root", "", "target worktree (prepared by scripts/starter-upgrade-entry.sh)")
	skipModuleCheck := flags.Bool("skip-module-check", false, "verify without the module removal drill (CI's modules.yml runs it after commit)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *version == "" || *targetRoot == "" {
		return fmt.Errorf("upgrade: --version and --target-root are required; run make starter-upgrade")
	}
	return upgrade(upgradeOptions{
		version: *version, continueRun: *continueRun, projectRoot: *projectRoot, targetRoot: *targetRoot,
		skipModuleCheck: *skipModuleCheck,
	})
}

func upgrade(options upgradeOptions) error {
	gitDir := func(name string) (string, error) { return gitPath(options.projectRoot, name) }
	statePath, err := gitDir("starter-upgrade/state.json")
	if err != nil {
		return err
	}
	mergeHead, err := gitDir("MERGE_HEAD")
	if err != nil {
		return err
	}
	state, err := loadUpgradeState(statePath)
	if err != nil {
		return err
	}
	if state.Target != "" && state.Target != options.version {
		// 合并之前（precheck、drift）工作区还没动过，可以换目标重新开始，例如目标版本的工具有缺陷、改用修复后的补丁版本。
		if !beforeMerge(state.Stage) || exists(mergeHead) {
			return fmt.Errorf("upgrade: unfinished target %s", state.Target)
		}
		state = upgradeState{}
	}
	if state.Stage == "" {
		if out, err := gitOutput(options.projectRoot, "status", "--porcelain"); err != nil {
			return err
		} else if out != "" {
			return fmt.Errorf("upgrade: initial workspace must be clean")
		}
		if exists(mergeHead) {
			return fmt.Errorf("upgrade: initial merge already in progress")
		}
		state.Base, state.BaseCommit, err = upgradeBase(options.projectRoot, options.version)
		if err != nil {
			return err
		}
		state.Stage = "precheck"
	}
	state.Target = options.version
	if options.continueRun && state.Pending != "" {
		state.Confirmed = append(state.Confirmed, state.Pending)
		state.Pending = ""
	}
	if err := saveUpgradeState(statePath, state); err != nil {
		return err
	}
	changelog, err := os.ReadFile(filepath.Join(options.targetRoot, "starter-changelog.md"))
	if err != nil {
		return err
	}
	notes := upgradeNotes(string(changelog), state.Base, state.Target)
	// pause 停下：打印原因、该小节的升级说明、续跑方法和状态行。
	pause := func(point, message string) error {
		fmt.Println(message)
		if n := notes[point]; n != "" {
			fmt.Printf("升级说明 · %s：\n%s\n", point, n)
		}
		fmt.Printf("完成后执行 make starter-upgrade VERSION=%s CONTINUE=1 续跑。\n", state.Target)
		fmt.Printf("%s stopped point=%s\n", statusPrefix, point)
		return saveUpgradeState(statePath, state)
	}
	// stop 在需要人工确认且还没确认时记下停点并停下，返回 true。
	stop := func(point string, needed bool, message string) (bool, error) {
		if !needed || slices.Contains(state.Confirmed, point) {
			return false, nil
		}
		state.Pending = point
		return true, pause(point, message)
	}
	for {
		fmt.Printf("升级基线：%s（已包含 starter 提交 %.7s）；目标：%s\n", state.Base, state.BaseCommit, state.Target)
		switch state.Stage {
		case "precheck":
			printNotes(notes)
			if stopped, err := stop(pointPrecheck, notes[pointPrecheck] != "", "请先完成升级说明里的“合并前”事项。"); stopped || err != nil {
				return err
			}
			state.Stage = "drift"
		case "drift":
			if state.BaseCommit == "" { // 旧版本工具写下的状态没有这一项；合并之前 HEAD 没变，现在算结果相同
				if _, state.BaseCommit, err = upgradeBase(options.projectRoot, options.version); err != nil {
					return err
				}
			}
			fileDrift, err := starterFileDrift(options, state.BaseCommit)
			if err != nil {
				return err
			}
			specDrift, err := ownershipDrift(options.projectRoot, state.BaseCommit, options.version)
			if err != nil {
				return err
			}
			if stopped, err := stop(pointDrift, len(fileDrift)+len(specDrift) > 0, driftMessage(fileDrift, specDrift)); stopped || err != nil {
				return err
			}
			state.Stage = "merge"
		case "merge":
			if !exists(mergeHead) {
				if err := mergeTarget(options.projectRoot, options.version, mergeHead); err != nil {
					return err
				}
			}
			// starter 所有的文件一律取目标版本，不论合并时是否冲突：项目对它们的改动是否保留不能取决于碰巧冲突与否。
			// 已删除模块的文件也先取回，由 replay 按目标版本重新删除。
			paths, err := starterOwnedPaths(options.targetRoot, options.version, options.version, nil)
			if err != nil {
				return err
			}
			if len(paths) > 0 {
				if err := run(options.projectRoot, append([]string{"git", "checkout", options.version, "--"}, paths...)...); err != nil {
					return err
				}
				if err := run(options.projectRoot, append([]string{"git", "add", "--"}, paths...)...); err != nil {
					return err
				}
			}
			if err := resolveRegeneratedConflicts(options.projectRoot, options.version); err != nil {
				return err
			}
			remaining, err := gitOutput(options.projectRoot, "diff", "--name-only", "--diff-filter=U")
			if err != nil {
				return err
			}
			if remaining != "" {
				message := "请解决并暂存以下共享/项目文件冲突：\n" + remaining
				if strings.Contains(remaining, "pnpm-lock.yaml") {
					message += "\npnpm-lock.yaml 不能按行合并：先解决 package.json，再以项目一侧为起点（git checkout --ours），" +
						"在 web/admin 执行 pnpm install 重新解析后暂存。"
				}
				return pause(pointConflict, message)
			}
			state.Stage = "replay"
		case "replay":
			remaining, err := gitOutput(options.projectRoot, "diff", "--name-only", "--diff-filter=U")
			if err != nil {
				return err
			}
			if remaining != "" {
				return fmt.Errorf("upgrade: unmerged paths: %s", remaining)
			}
			removed, err := removedModules(options.projectRoot)
			if err != nil {
				return err
			}
			if len(removed) > 0 {
				plan, err := compute(repository{root: options.projectRoot, target: options.version}, removed)
				if err != nil {
					return err
				}
				if err := apply(options.projectRoot, plan, applyOptions{NoRecord: true}); err != nil {
					return err
				}
			}
			// 先生成不先 tidy：业务代码可能还引用目标版本已改名的包，tidy 会失败，要等"合并后迁移前"改完。
			if err := run(options.projectRoot, "go", "generate", "./..."); err != nil {
				return err
			}
			if err := regenerateAdmin(options.projectRoot); err != nil {
				return err
			}
			state.Stage = "build"
		case "build":
			if stopped, err := stop(pointBeforeMigrate, notes[pointBeforeMigrate] != "",
				"代码已合并并重新生成。请完成升级说明里的“合并后迁移前”事项，改到 go build ./... 通过。"); stopped || err != nil {
				return err
			}
			for _, command := range [][]string{{"go", "mod", "tidy"}, {"go", "build", "./..."}} {
				if err := run(options.projectRoot, command...); err != nil {
					return err
				}
			}
			state.Stage = "migrate"
		case "migrate":
			if err := run(options.projectRoot, "go", "run", "./cmd/api", "migrate", "up"); err != nil {
				return err
			}
			state.Stage = "after-migrate"
		case "after-migrate":
			if stopped, err := stop(pointAfterMigrate, notes[pointAfterMigrate] != "", "请完成升级说明里的“迁移后”事项。"); stopped || err != nil {
				return err
			}
			state.Stage = "verify"
		case "verify":
			if err := run(options.projectRoot, "go", "test", "./..."); err != nil {
				return err
			}
			if options.skipModuleCheck {
				fmt.Println("跳过模块删除演练（SKIP_MODULE_CHECK）：提交后由 CI 的 modules.yml 运行，或本地执行 make check-modules。")
			} else {
				modules, err := allModules(options.projectRoot)
				if err != nil {
					return err
				}
				if err := check(options.projectRoot, modules); err != nil {
					return err
				}
			}
			state.Stage = "complete"
		case "complete":
			fmt.Printf("升级流程完成：%s。工具不提交，下一步：\n", state.Target)
			fmt.Println("1. 用 git status、git diff --cached 复核结果，提交（合并未提交时一并提交 merge）；")
			fmt.Println("2. project/starter-patches.md 里仍需要的补丁重新应用到对应 starter 文件；")
			if n := notes["部署后"]; n != "" {
				fmt.Println("3. 所有实例升级后执行部署后事项：\n" + n)
			}
			fmt.Printf("%s complete target=%s\n", statusPrefix, state.Target)
			return saveUpgradeState(statePath, state)
		default:
			return fmt.Errorf("upgrade: unknown stage %s", state.Stage)
		}
		if err := saveUpgradeState(statePath, state); err != nil {
			return err
		}
	}
}

// driftMessage 区分两类漂移：starter 文件合并后恢复为目标版本；spec 是共享文件，保留三方合并结果，工具不恢复。
func driftMessage(files, spec []string) string {
	var parts []string
	if len(files) > 0 {
		parts = append(parts, "项目改过以下 starter 文件，合并后恢复为目标版本；仍需要的改动先登记在 project/starter-patches.md，"+
			"升级完成后重新应用：\n"+strings.Join(files, "\n"))
	}
	if len(spec) > 0 {
		parts = append(parts, "项目改过共享 spec 里以下 starter 操作、schema 或 tag 定义（含描述里的场景）。spec 保留三方合并结果，不会恢复为目标版本；"+
			"合并后与目标版本对齐，仍需要的改动登记在 project/starter-patches.md：\n"+strings.Join(spec, "\n"))
	}
	return strings.Join(parts, "\n")
}

// resolveRegeneratedConflicts 解决之后会重新生成的文件的冲突，不让它们拦住升级：派生文件取目标版本，由 replay
// 重新生成；go.sum 取两边的并集，由 build 阶段的 go mod tidy 收口。
func resolveRegeneratedConflicts(root, version string) error {
	conflicted, err := gitPaths(root, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return err
	}
	for _, file := range conflicted {
		switch {
		case regenerated(file):
			if exec.Command("git", "-C", root, "cat-file", "-e", version+":"+file).Run() == nil {
				if err := run(root, "git", "checkout", version, "--", file); err != nil {
					return err
				}
				if err := run(root, "git", "add", "--", file); err != nil {
					return err
				}
			} else if err := run(root, "git", "rm", "-q", "--", file); err != nil {
				return err
			}
		case goSum(file):
			ours, errOurs := gitOutput(root, "show", ":2:"+file)
			theirs, errTheirs := gitOutput(root, "show", ":3:"+file)
			if errOurs != nil || errTheirs != nil {
				continue
			}
			lines := slices.Compact(slices.Sorted(slices.Values(slices.Concat(strings.Split(ours, "\n"), strings.Split(theirs, "\n")))))
			if err := os.WriteFile(filepath.Join(root, file), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
				return err
			}
			if err := run(root, "git", "add", "--", file); err != nil {
				return err
			}
		}
	}
	return nil
}

// mergeTarget 合并目标版本；有冲突时 git merge 失败但 MERGE_HEAD 存在，交给后续步骤处理。
func mergeTarget(root, version, mergeHead string) error {
	if err := run(root, "git", "merge", version); err != nil && !exists(mergeHead) {
		return err
	}
	return nil
}

func beforeMerge(stage string) bool {
	return stage == "complete" || stage == "precheck" || stage == "drift"
}

// upgradeBase 返回项目已经合并的最新 starter 版本和最新 starter 提交。版本是同时是 HEAD 和目标版本祖先的 tag（业务项目和
// starter 共享 tag 命名空间，项目自己的 tag 如 v1.0.0 不是目标版本的祖先，不会被选中），没有这样的 tag 时是 merge-base；
// 提交是 HEAD 与目标版本的 merge-base，项目快进合并过还没发版的 starter 提交时比 tag 新，漂移要按它比较，否则 starter
// 自己在 tag 之后的改动会被当成项目的改动。
func upgradeBase(root, target string) (version, commit string, err error) {
	commit, err = gitOutput(root, "merge-base", "HEAD", target)
	if err != nil {
		return "", "", err
	}
	out, err := gitOutput(root, "tag", "--merged", "HEAD", "--sort=-v:refname")
	if err != nil {
		return "", "", err
	}
	for _, tag := range strings.Fields(out) {
		if tag == target {
			continue
		}
		if exec.Command("git", "-C", root, "merge-base", "--is-ancestor", tag, target).Run() == nil {
			return tag, commit, nil
		}
	}
	return commit, commit, nil
}

// starterFileDrift 列出合并时会被 starter 版本覆盖、项目的内容会丢的文件：基线里的 starter 文件被项目改过，以及目标版本
// 新增的 starter 文件和项目已有的同路径文件冲突。内容已经和目标版本相同的（例如提前同步了上游的修复）合并不会丢任何
// 东西，不算漂移。
func starterFileDrift(options upgradeOptions, base string) ([]string, error) {
	removed, err := removedModules(options.projectRoot)
	if err != nil {
		return nil, err
	}
	baseFiles, err := repository{root: options.targetRoot, target: base}.Files()
	if err != nil {
		return nil, err
	}
	targetFiles, err := repository{root: options.targetRoot, target: options.version}.Files()
	if err != nil {
		return nil, err
	}
	// 每个版本只用它自己有的模块算删除闭包：基线还没有的模块（目标版本新增、项目在升级前就声明不要的）谈不上漂移；
	// 目标版本里也不存在的模块照旧由重放报错。
	existing := func(files []string) []string {
		modules := modinfo.List(files)
		return slices.DeleteFunc(slices.Clone(removed), func(m string) bool { return !slices.Contains(modules, m) })
	}
	basePaths, err := starterOwnedPaths(options.targetRoot, base, options.version, existing(baseFiles))
	if err != nil {
		return nil, err
	}
	targetPaths, err := starterOwnedPaths(options.targetRoot, options.version, options.version, existing(targetFiles))
	if err != nil {
		return nil, err
	}
	changedSinceBase, err := changedPaths(options.projectRoot, base, "")
	if err != nil {
		return nil, err
	}
	differsFromTarget, err := changedPaths(options.projectRoot, options.version, "")
	if err != nil {
		return nil, err
	}
	// 只算两边都有、内容不同的（M、T）：项目里没有的新文件合并时直接加入，不会丢东西。
	collidesWithTarget, err := changedPaths(options.projectRoot, options.version, "MT")
	if err != nil {
		return nil, err
	}
	inBase := make(map[string]bool, len(baseFiles))
	for _, file := range baseFiles {
		inBase[file] = true
	}
	var out []string
	for _, path := range basePaths {
		if changedSinceBase[path] && differsFromTarget[path] {
			out = append(out, path)
		}
	}
	for _, path := range targetPaths {
		if !inBase[path] && collidesWithTarget[path] {
			out = append(out, path)
		}
	}
	return out, nil
}

// changedPaths 是项目工作区（已跟踪的文件）相对 rev 有差异的路径，filter 非空时按 git diff --diff-filter 过滤。关掉
// 改名检测：改名的两端都要按各自的路径出现。
func changedPaths(root, rev, filter string) (map[string]bool, error) {
	args := []string{"diff", "--name-only", "--no-renames"}
	if filter != "" {
		args = append(args, "--diff-filter="+filter)
	}
	list, err := gitPaths(root, append(args, rev, "--")...)
	if err != nil {
		return nil, err
	}
	paths := make(map[string]bool, len(list))
	for _, path := range list {
		paths[path] = true
	}
	return paths, nil
}

func loadUpgradeState(path string) (upgradeState, error) {
	var state upgradeState
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	return state, json.Unmarshal(data, &state)
}

func saveUpgradeState(path string, state upgradeState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// gitPath 是 git 目录里的路径；项目根是 git worktree 时 .git 是文件，不能直接拼接。
func gitPath(root, name string) (string, error) {
	p, err := gitOutput(root, "rev-parse", "--git-path", name)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	return p, nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// gitPaths 运行列出路径的 git 子命令（args[0]），在子命令后加 -z 并按 NUL 切分：不受 core.quotePath 影响，非 ASCII、
// 带空格的路径原样返回。
func gitPaths(root string, args ...string) ([]string, error) {
	full := append([]string{"-C", root, args[0], "-z"}, args[1:]...)
	out, err := exec.Command("git", full...).Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	var paths []string
	for path := range strings.SplitSeq(string(out), "\x00") {
		if path != "" {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func gitOutput(root string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}
