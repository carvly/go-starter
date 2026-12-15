package apispec_test

import (
	"strings"
	"testing"

	"app.local/internal/platform/apispec"
)

func TestParseAPIOperations_EffectiveSecurity(t *testing.T) {
	ops, err := apispec.ParseAPIOperations([]byte(`
security: [{bearerAuth: []}]
tags: [{name: m}]
paths:
  /plain: {get: {tags: [m]}}
  /public: {get: {tags: [m], security: []}}
  /optional: {get: {tags: [m], security: [{}, {bearerAuth: []}]}}
  /items/{id}: {post: {tags: [m], security: [{bearerAuth: [recent_auth]}]}}
  /pro: {get: {tags: [m], security: [{bearerAuth: [member]}]}}
  /both: {delete: {tags: [m], security: [{bearerAuth: [member, recent_auth]}]}}
`))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]apispec.Access{}
	for _, o := range ops {
		got[o.Method+" "+o.Route] = o.Access
	}
	want := map[string]apispec.Access{
		"GET /v1/plain":      {},
		"GET /v1/public":     {},
		"GET /v1/optional":   {},
		"POST /v1/items/:id": {RecentAuth: true},
		"GET /v1/pro":        {Member: true},
		"DELETE /v1/both":    {RecentAuth: true, Member: true},
	}
	if len(got) != len(want) {
		t.Fatalf("ops = %v", got)
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s = %+v, want %+v", k, got[k], w)
		}
	}
}

func TestParseAPIOperations_RejectsEachMistake(t *testing.T) {
	for name, tc := range map[string]struct{ spec, want string }{
		"根级带角色": {`
security: [{bearerAuth: [member]}]
paths: {/a: {get: {tags: [m]}}}`, "根级 security 不能带角色"},
		"不认识的角色":   {`paths: {/a: {get: {tags: [m], security: [{bearerAuth: [vip]}]}}}`, `"vip" 不认识`},
		"会员带级别":    {`paths: {/a: {get: {tags: [m], security: [{bearerAuth: ["member:2"]}]}}}`, "会员不分级别"},
		"和登录可选并存":  {`paths: {/a: {get: {tags: [m], security: [{}, {bearerAuth: [member]}]}}}`, "只能有这一项"},
		"两种方式":     {`paths: {/a: {get: {tags: [m], security: [{bearerAuth: [member]}, {bearerAuth: [recent_auth]}]}}}`, "只能有这一项"},
		"一项里两个方案":  {`paths: {/a: {get: {tags: [m], security: [{bearerAuth: [recent_auth], other: []}]}}}`, "只能有一个鉴权方案"},
		"没有 tag":   {`paths: {/a: {get: {tags: []}}}`, "要恰好有一个 tag"},
		"多个 tag":   {`paths: {/a: {get: {tags: [m, m]}}}`, "要恰好有一个 tag"},
		"tag 没有声明": {`paths: {/a: {get: {tags: [catalog-reviews]}}}`, "tag catalog-reviews 没有在顶层 tags 里声明"},
	} {
		_, err := apispec.ParseAPIOperations([]byte("tags: [{name: m}]\n" + tc.spec))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want 含 %q", name, err, tc.want)
		}
	}
}
