package apispec_test

import (
	"slices"
	"strings"
	"testing"

	"app.local/internal/platform/apispec"
)

const nestedSpec = `
tags:
  - {name: bazi, summary: 八字}
  - {name: bazi-journal, summary: 心历, parent: bazi}
  - {name: bazi-cards, summary: 卡牌, parent: bazi}
  - {name: user, summary: 用户}
paths:
  /profile: {get: {tags: [bazi], summary: 出生资料, x-permission: bazi:read, security: [{bearerAuth: [member]}]}}
  /journal: {post: {tags: [bazi-journal], summary: 写觉察, x-permission: bazi:write, security: [{bearerAuth: [member]}]}}
  /me: {get: {tags: [user], summary: 我, x-permission: authenticated}}
`

// 子 tag 只用于文档分组：模块归属、权限页分组和会员依赖都按根 tag。
func TestParse_SubTagOperationsBelongToRootTag(t *testing.T) {
	ops, err := apispec.ParseAdminOperations([]byte(nestedSpec))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, o := range ops {
		got = append(got, o.Route+" "+o.Tag+" "+o.TagSummary)
	}
	want := []string{"/admin/v1/journal bazi 八字", "/admin/v1/me user 用户", "/admin/v1/profile bazi 八字"}
	if !slices.Equal(got, want) {
		t.Fatalf("admin ops = %v, want %v", got, want)
	}
	apiOps, err := apispec.ParseAPIOperations([]byte(nestedSpec))
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range apiOps {
		if o.Route == "/v1/journal" && (o.Tag != "bazi" || !o.Access.Member) {
			t.Fatalf("子 tag 下的操作 = %+v, want tag bazi 且是会员门槛", o)
		}
	}
}

func TestModuleTags(t *testing.T) {
	got, err := apispec.ModuleTags([]byte(nestedSpec))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !slices.Equal(got["bazi"], []string{"bazi", "bazi-cards", "bazi-journal"}) || !slices.Equal(got["user"], []string{"user"}) {
		t.Fatalf("ModuleTags = %v", got)
	}
}

func TestParse_RejectsInvalidSubTags(t *testing.T) {
	for name, tc := range map[string]struct{ tags, want string }{
		"parent 不存在": {"  - {name: bazi-x, parent: bazi}\n", "parent bazi 没有声明"},
		"两层":         {"  - {name: a}\n  - {name: a-b, parent: a}\n  - {name: a-b-c, parent: a-b}\n", "子 tag 只有一层"},
		"缺前缀":        {"  - {name: a}\n  - {name: journal, parent: a}\n", "要以 a- 开头"},
	} {
		spec := []byte("tags:\n" + tc.tags + "paths: {}\n")
		for _, parse := range []func() error{
			func() error { _, err := apispec.ParseAPIOperations(spec); return err },
			func() error { _, err := apispec.ParseAdminOperations(spec); return err },
			func() error { _, err := apispec.ModuleTags(spec); return err },
		} {
			if err := parse(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: err = %v, want %q", name, err, tc.want)
			}
		}
	}
}
