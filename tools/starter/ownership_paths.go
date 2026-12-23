package main

import (
	"path"
	"slices"
	"strings"

	"app.local/tools/modinfo"
)

// sharedList 是 starter 仓库里允许业务项目修改的文件：升级时三方合并，不按目标版本覆盖。
const sharedList = "starter-shared.txt"

// starterOwnedPaths 是 filesRev 版本里 starter 所有的文件：starter 仓库里的文件默认都归 starter，除了 rulesRev 版本的
// starter-shared.txt 列出的共享文件（按 modinfo.Owns 匹配）、派生文件和锁文件（见 docs/agents/project.md 的"所有权"）。
// 共享清单一律取目标版本的：漂移和合并按同一套规则，基线还没有这份清单时也能算。removed 里的模块（及其依赖闭包）已被
// 项目删除，它们的路径不算。
func starterOwnedPaths(root, filesRev, rulesRev string, removed []string) ([]string, error) {
	list, err := repository{root: root, target: rulesRev}.Read(sharedList)
	if err != nil {
		return nil, err
	}
	shared := listedPaths(list)
	repo := repository{root: root, target: filesRev}
	files, err := repo.Files()
	if err != nil {
		return nil, err
	}
	var excluded []string
	if len(removed) > 0 {
		plan, err := compute(repo, removed)
		if err != nil {
			return nil, err
		}
		excluded = plan.Paths
	}
	var out []string
	for _, file := range files {
		if ownedByAny(file, shared) || derivedOrLock(file) || ownedByAny(file, excluded) {
			continue
		}
		out = append(out, file)
	}
	slices.Sort(out)
	return out, nil
}

func listedPaths(list string) []string {
	var out []string
	for line := range strings.SplitSeq(list, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out
}

// ownedByAny 报告 file 是否属于任一登记路径（规则见 modinfo.Owns：目录前缀或路径段）。
func ownedByAny(file string, paths []string) bool {
	return slices.ContainsFunc(paths, func(p string) bool { return modinfo.Owns(p, file) })
}

// derivedOrLock 是从来源重新生成的文件、锁文件，以及项目自己的 CI 工作流（.github/workflows/project-*）。
func derivedOrLock(file string) bool {
	return regenerated(file) || goSum(file) || path.Base(file) == "pnpm-lock.yaml" ||
		strings.HasPrefix(file, ".github/workflows/project-")
}

func goSum(file string) bool { return path.Base(file) == "go.sum" }

// regenerated 是升级流程会从来源重新生成的派生文件。
func regenerated(file string) bool {
	return strings.Contains(file, ".gen.") || strings.HasSuffix(file, "schema.d.ts")
}
