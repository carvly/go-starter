package main

import (
	"regexp"
	"slices"
	"strings"

	"app.local/tools/internal/specmap"
)

// removeFromSpec 删除带这些 tag（被删模块的根 tag 和子 tag）的操作、这些 tag 的定义，以及因此不再被引用的 schema；
// 其余原文不动。
func removeFromSpec(spec string, tags []string) (string, error) {
	doc, err := specmap.Parse([]byte(spec))
	if err != nil {
		return "", err
	}
	var drop []specmap.Range
	remaining := map[string]int{}
	removed := map[string]int{}
	for _, op := range doc.Operations {
		if slices.ContainsFunc(op.Tags, func(tag string) bool { return slices.Contains(tags, tag) }) {
			drop = append(drop, op.Range)
			removed[op.Path]++
		} else {
			remaining[op.Path]++
		}
	}
	for path, n := range removed {
		if n > 0 && remaining[path] == 0 {
			// 操作全删光的 path item 整个删掉，不留只剩 parameters 的空壳。
			drop = append(drop, doc.Paths[path])
		}
	}
	for _, tag := range tags {
		if r, ok := doc.TagDefs[tag]; ok {
			drop = append(drop, r)
		}
	}
	return pruneUnreferencedSchemas(unlinkTags(doc.Delete(drop), tags))
}

// unlinkTags 把指向这些 tag 的文档深链（[文字](#/<tag>)、[文字](#/<tag>/...)）改写为纯文字，其余原文不动。
// 描述里的场景会链接到其他模块，模块删掉后链接失效；api 包的测试禁止 #/ 链接带 title，这里的匹配因此完整。
// 代码块（``` 或 ~~~ 围起来的行）里的内容不是链接，与 api 包检查链接时的规则一致。
func unlinkTags(spec string, tags []string) string {
	if len(tags) == 0 {
		return spec
	}
	res := make([]*regexp.Regexp, len(tags))
	for i, tag := range tags {
		res[i] = regexp.MustCompile(`\[([^\[\]]*)\]\(#/` + regexp.QuoteMeta(tag) + `(?:/[^)]*)?\)`)
	}
	lines := strings.Split(spec, "\n")
	fence := ""
	for i, line := range lines {
		if marker := fenceMarker(line); marker != "" {
			switch {
			case fence == "":
				fence = marker
			case strings.HasPrefix(marker, fence[:1]) && len(marker) >= len(fence) && strings.TrimSpace(line) == marker:
				fence = ""
			}
			continue
		}
		if fence != "" {
			continue
		}
		for _, re := range res {
			line = re.ReplaceAllString(line, "$1")
		}
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}

// fenceMarker 是代码块围栏行开头的 ```、~~~（三个及以上），不是围栏行时为空。
func fenceMarker(line string) string {
	t := strings.TrimSpace(line)
	for _, c := range []string{"`", "~"} {
		n := len(t) - len(strings.TrimLeft(t, c))
		if n >= 3 {
			return t[:n]
		}
	}
	return ""
}

// pruneUnreferencedSchemas 删除 schemas 里没有被 schemas 之外的内容（直接或间接）引用的定义。
func pruneUnreferencedSchemas(spec string) (string, error) {
	doc, err := specmap.Parse([]byte(spec))
	if err != nil {
		return "", err
	}
	if len(doc.Schemas) == 0 {
		return spec, nil
	}
	var schemaRanges []specmap.Range
	for _, r := range doc.Schemas {
		schemaRanges = append(schemaRanges, r)
	}
	outside := doc.Delete(schemaRanges)
	var roots []string
	for _, match := range referenced(outside) {
		roots = append(roots, match[1])
	}
	keep := schemaClosure(roots, schemaTexts(doc))
	var drop []specmap.Range
	for name, r := range doc.Schemas {
		if !keep[name] {
			drop = append(drop, r)
		}
	}
	if len(drop) == 0 {
		return spec, nil
	}
	return doc.Delete(drop), nil
}
