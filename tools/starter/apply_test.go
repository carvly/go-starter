package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestApplyRemovesModulesAndRecords(t *testing.T) {
	root := testRepository(t)
	plan, err := compute(repository{root: root}, []string{"beta"})
	if err != nil {
		t.Fatal(err)
	}
	if err := apply(root, plan, applyOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"internal/modules/beta", "internal/modules/gamma", "internal/app/adapters_beta_alpha.go"} {
		if _, err := os.Stat(root + "/" + path); !os.IsNotExist(err) {
			t.Errorf("%s still exists", path)
		}
	}
	removed, err := removedModules(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(removed, []string{"beta", "gamma"}) {
		t.Fatalf("removed = %v, want [beta gamma]", removed)
	}
}

// 模块的 tag 集合是根 tag 加子 tag（include-tags 列出全部）：删除模块时它们的操作、tag 定义和场景链接一起删干净，
// 其它模块原样保留。
func TestApplyRemovesModuleWithSubTags(t *testing.T) {
	root := testRepository(t)
	writeFiles(t, root, map[string]string{
		"internal/modules/beta/adminapi/oapi/config.yaml":  "include-tags: [betas, betas-journal]\n",
		"internal/modules/alpha/adminapi/oapi/config.yaml": "include-tags: [alphas]\n",
		"api/admin.yaml": `openapi: 3.2.0
tags:
  - name: alphas
    description: |
      见 [评价](#/betas/betas-journal) 和 [写评价](#/betas/betas-journal/createreview)。
  - name: betas
  - name: betas-journal
    parent: betas
paths:
  /alphas: {get: {operationId: listAlphas, tags: [alphas]}}
  /betas: {get: {operationId: listBetas, tags: [betas]}}
  /betas/reviews: {post: {operationId: createReview, tags: [betas-journal]}}
`,
	})
	plan, err := compute(repository{root: root}, []string{"beta"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.AdminTags, []string{"betas", "betas-journal"}) {
		t.Fatalf("admin tags = %v, want [betas betas-journal]", plan.AdminTags)
	}
	if err := apply(root, plan, applyOptions{}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(root + "/api/admin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, gone := range []string{"betas", "createReview", "#/"} {
		if strings.Contains(got, gone) {
			t.Errorf("删除后 admin.yaml 仍含 %q：\n%s", gone, got)
		}
	}
	if !strings.Contains(got, "listAlphas") || !strings.Contains(got, "见 评价 和 写评价。") {
		t.Errorf("其它模块的操作或退化后的链接文字不对：\n%s", got)
	}
}
