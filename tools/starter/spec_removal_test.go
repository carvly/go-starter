package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemoveFromSpec_KeepsReferencedSchemas(t *testing.T) {
	dir := t.TempDir()
	spec := filepath.Join(dir, "admin.yaml")
	content := `paths:
  /users:
    get:
      operationId: listUsers
      tags: [users]
      parameters:
        - name: status
          in: query
          schema:
            $ref: "#/components/schemas/UserStatus"
  /products:
    get:
      operationId: listProducts
      tags: [products]
components:
  schemas:
    UserStatus:
      type: string
    ProductList:
      type: object
`
	if err := os.WriteFile(spec, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := removeFromSpec(content, []string{"products"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "UserStatus:") {
		t.Error("保留的 UserStatus 被误删")
	}
	if strings.Contains(got, "ProductList:") {
		t.Error("未被引用的 ProductList 没有删除")
	}
}

func TestRemoveFromSpec_BlockStyleTags(t *testing.T) {
	content := `tags:
  - name: users
  - name: products
paths:
  /products:
    parameters:
      - name: id
        in: path
    get:
      operationId: getProduct
      tags:
        - products
      responses:
        "200":
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/Product"
  /users:
    get:
      operationId: listUsers
      tags: [users]
components:
  schemas:
    Product:
      type: object
`
	got, err := removeFromSpec(content, []string{"products"})
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"/products", "getProduct", "name: products", "Product:"} {
		if strings.Contains(got, gone) {
			t.Errorf("块状 tags 的操作没删干净，仍有 %q：\n%s", gone, got)
		}
	}
	if !strings.Contains(got, "listUsers") {
		t.Errorf("误删了其它操作：\n%s", got)
	}
}

func TestRemoveFromSpec_UnlinksRemovedTag(t *testing.T) {
	content := `openapi: 3.2.0
info:
  description: |
    登录见 [微信小程序登录](#/user/微信小程序登录)，后台用户见 [用户](#/users)。
tags:
  - name: user
    description: |
      ## 微信小程序登录
  - name: users
    description: 后台用户
  - name: billing
    description: |
      前置：已登录，见 [微信小程序登录](#/user/%E5%BE%AE%E4%BF%A1)；先调 [登录](#/user/nativelogin)，
      再看 [模块](#/user)、[后台用户](#/users/listusers)、[下单](#/billing/createorder)。
paths:
  /login:
    post:
      operationId: nativeLogin
      tags: [user]
`
	got, err := removeFromSpec(content, []string{"user"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"登录见 微信小程序登录，后台用户见 [用户](#/users)。",
		"前置：已登录，见 微信小程序登录；先调 登录，",
		"再看 模块、[后台用户](#/users/listusers)、[下单](#/billing/createorder)。",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("删除 user 后应有 %q：\n%s", want, got)
		}
	}
}

func TestRemoveFromSpec_KeepsLinksInCodeBlocks(t *testing.T) {
	content := "openapi: 3.2.0\ntags:\n  - name: user\n  - name: billing\n    description: |\n" +
		"      见 [登录](#/user/nativelogin)。\n\n" +
		"      ```markdown\n      [登录](#/user/nativelogin)\n      ```\n\n" +
		"      ~~~~\n      [登录](#/user)\n      ```\n      [登录](#/user)\n      ~~~~\n" +
		"      之后 [模块](#/user)。\n" +
		"paths: {}\n"
	got, err := removeFromSpec(content, []string{"user"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"      见 登录。\n", "      [登录](#/user/nativelogin)\n      ```\n", "      [登录](#/user)\n      ```\n      [登录](#/user)\n      ~~~~\n", "      之后 模块。\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("代码块外的链接应退化、代码块内保持原样，缺少 %q：\n%s", want, got)
		}
	}
}
