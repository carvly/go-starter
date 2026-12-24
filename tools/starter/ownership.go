package main

import (
	"fmt"
	"maps"
	"slices"

	"app.local/tools/internal/specmap"
	"app.local/tools/modinfo"
)

// ownershipDrift 列出项目相对基线改过、且和目标版本也不一样的 starter 操作、它们引用的 schema 和 starter tag 的定义（含
// 描述里的场景）。已经和目标版本相同的（例如提前同步了上游的改动）合并后不需要对齐，不算漂移，和 starterFileDrift 一致。
func ownershipDrift(root, base, target string) ([]string, error) {
	current := repository{root: root}
	// 基线是 starter 的提交，里面的模块都是 starter 模块。
	baseFiles, err := repository{root: root, target: base}.Files()
	if err != nil {
		return nil, err
	}
	tags := starterTags(current, modinfo.List(baseFiles))
	unlinked, err := removedTags(root, base)
	if err != nil {
		return nil, err
	}
	unlinkedTarget, err := removedTags(root, target)
	if err != nil {
		return nil, err
	}
	var problems []string
	for _, name := range []string{"api/openapi.yaml", "api/admin.yaml"} {
		// 删除模块会把同一份 spec 里指向它的链接退化为纯文字，这是项目与基线之间唯一合理的差异：两边全文都退化后再比，
		// 操作、schema 和 tag 定义的描述因此一并覆盖。
		before, err := parseAt(repository{root: root, target: base}, name, unlinked[name])
		if err != nil {
			return nil, err
		}
		after, err := parseAt(current, name, unlinked[name])
		if err != nil {
			return nil, err
		}
		goal, err := parseAt(repository{root: root, target: target}, name, unlinkedTarget[name])
		if err != nil {
			return nil, err
		}
		beforeOps, afterOps, goalOps := taggedOperations(before, tags), taggedOperations(after, tags), taggedOperations(goal, tags)
		keys := map[string]bool{}
		for key := range beforeOps {
			keys[key] = true
		}
		for key := range afterOps {
			keys[key] = true
		}
		for _, key := range slices.Sorted(maps.Keys(keys)) {
			if beforeOps[key] != afterOps[key] && afterOps[key] != goalOps[key] {
				problems = append(problems, fmt.Sprintf("%s: starter operation changed: %s", name, key))
			}
		}
		beforeSchemas, afterSchemas, goalSchemas := schemaTexts(before), schemaTexts(after), schemaTexts(goal)
		var roots []string
		for _, block := range slices.Concat(slices.Collect(maps.Values(beforeOps)), slices.Collect(maps.Values(afterOps))) {
			for _, match := range referenced(block) {
				roots = append(roots, match[1])
			}
		}
		all := schemaClosure(roots, beforeSchemas)
		maps.Copy(all, schemaClosure(roots, afterSchemas))
		for _, schemaName := range slices.Sorted(maps.Keys(all)) {
			if beforeSchemas[schemaName] != afterSchemas[schemaName] && afterSchemas[schemaName] != goalSchemas[schemaName] {
				problems = append(problems, fmt.Sprintf("%s: starter schema changed: %s", name, schemaName))
			}
		}
		for _, tag := range slices.Sorted(maps.Keys(tags)) {
			beforeDef, inBefore := before.TagDefs[tag]
			afterDef, inAfter := after.TagDefs[tag]
			if !inBefore && !inAfter {
				continue
			}
			goalDef, inGoal := goal.TagDefs[tag]
			changed := inBefore != inAfter || inBefore && before.Text(beforeDef) != after.Text(afterDef)
			matchesGoal := inAfter == inGoal && (!inAfter || after.Text(afterDef) == goal.Text(goalDef))
			if changed && !matchesGoal {
				problems = append(problems, fmt.Sprintf("%s: starter tag changed: %s", name, tag))
			}
		}
	}
	return problems, nil
}

// removedTags 是 starter-removed.yaml 里的模块在 base 版本中的 tag，按所在的 spec 分开：链接只在同一份 spec 内解析。
func removedTags(root, base string) (map[string][]string, error) {
	modules, err := removedModules(root)
	if err != nil {
		return nil, err
	}
	repo := repository{root: root, target: base}
	out := map[string][]string{}
	for _, module := range modules {
		for api, spec := range map[string]string{"httpapi": "api/openapi.yaml", "adminapi": "api/admin.yaml"} {
			content, err := repo.Read("internal/modules/" + module + "/" + api + "/oapi/config.yaml")
			if err != nil {
				continue
			}
			out[spec] = append(out[spec], includeTags(content)...)
		}
	}
	return out, nil
}

// parseAt 解析某个版本的 spec，解析前把指向 unlinked 的链接退化为纯文字。
func parseAt(repo repository, name string, unlinked []string) (*specmap.Doc, error) {
	content, err := repo.Read(name)
	if err != nil {
		return nil, err
	}
	content = unlinkTags(content, unlinked)
	doc, err := specmap.Parse([]byte(content))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return doc, nil
}
