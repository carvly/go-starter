package main

import (
	"regexp"

	"app.local/tools/internal/specmap"
)

var schemaRefRe = regexp.MustCompile(`\$ref:\s*["']?#/components/schemas/([A-Za-z0-9_]+)`)

func referenced(text string) [][]string {
	return schemaRefRe.FindAllStringSubmatch(text, -1)
}

// taggedOperations 是 spec 里带有任一指定 tag 的操作，键是 "METHOD /path"，值是原文。
func taggedOperations(doc *specmap.Doc, tags map[string]bool) map[string]string {
	out := map[string]string{}
	for _, op := range doc.Operations {
		for _, tag := range op.Tags {
			if tags[tag] {
				out[op.Key()] = doc.Text(op.Range)
				break
			}
		}
	}
	return out
}

// schemaTexts 是 components.schemas 下每个定义的原文。
func schemaTexts(doc *specmap.Doc) map[string]string {
	out := map[string]string{}
	for name, r := range doc.Schemas {
		out[name] = doc.Text(r)
	}
	return out
}

func schemaClosure(initial []string, definitions map[string]string) map[string]bool {
	seen := map[string]bool{}
	queue := append([]string(nil), initial...)
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if seen[name] {
			continue
		}
		seen[name] = true
		for _, match := range referenced(definitions[name]) {
			queue = append(queue, match[1])
		}
	}
	return seen
}

// starterTags 是 starter 模块在两份 spec 里的 tag：modules 是某个 starter 版本里的模块，tag 从 repo 的 oapi 配置读，
// 项目已经删掉的模块在 repo 里没有配置，不算。
func starterTags(repo repository, modules []string) map[string]bool {
	tags := map[string]bool{}
	for _, module := range modules {
		for _, api := range []string{"httpapi", "adminapi"} {
			content, err := repo.Read("internal/modules/" + module + "/" + api + "/oapi/config.yaml")
			if err != nil {
				continue
			}
			for _, tag := range includeTags(content) {
				tags[tag] = true
			}
		}
	}
	return tags
}
