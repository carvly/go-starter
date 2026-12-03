package specmap

import (
	"slices"
	"strings"
	"testing"
)

const sample = `openapi: 3.2.0
tags:
  - name: users
    summary: 用户
  # 商品的说明
  - name: products
    summary: 商品

paths:
  /users:
    get:
      operationId: listUsers
      tags: [users]
    post:
      operationId: createUser
      tags:
        - users
  # 商品
  /products:
    get:
      operationId: listProducts
      tags: [products]
components:
  schemas:
    User:
      type: object
    Product:
      type: object
`

func TestParse(t *testing.T) {
	d, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, op := range d.Operations {
		keys = append(keys, op.Key()+"="+strings.Join(op.Tags, ","))
	}
	want := []string{"GET /users=users", "POST /users=users", "GET /products=products"}
	if !slices.Equal(keys, want) {
		t.Fatalf("operations = %v, want %v", keys, want)
	}
	if got := d.Text(d.Operations[1].Range); !strings.Contains(got, "createUser") || strings.Contains(got, "# 商品") {
		t.Errorf("块状 tags 的操作范围不对：\n%s", got)
	}
	if got := d.Text(d.Paths["/products"]); !strings.HasPrefix(got, "  # 商品\n  /products:") {
		t.Errorf("path 范围应包含头部注释：\n%s", got)
	}
	if got := d.Text(d.TagDefs["products"]); !strings.HasPrefix(got, "  # 商品的说明") || strings.Contains(got, "paths") {
		t.Errorf("tag 定义范围不对：\n%s", got)
	}
	if got := d.Text(d.Schemas["Product"]); got != "    Product:\n      type: object" {
		t.Errorf("schema 范围不对：%q", got)
	}
	if d.SectionEnd["tags"] != 7 || d.SectionEnd["paths"] != 22 || d.SectionEnd["schemas"] != 28 {
		t.Errorf("SectionEnd = %v", d.SectionEnd)
	}
}

func TestDelete(t *testing.T) {
	d, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	got := d.Delete([]Range{d.Paths["/products"], d.TagDefs["products"], d.Schemas["Product"]})
	if strings.Contains(got, "products") || strings.Contains(got, "Product:") {
		t.Fatalf("没删干净：\n%s", got)
	}
	if _, err := Parse([]byte(got)); err != nil {
		t.Fatalf("删除后不是合法 YAML：%v\n%s", err, got)
	}
}

// 块标量的末行是 Markdown 标题（以 # 开头）时，它属于描述内容，不是注释：不能被算进下一个键的范围。
const headingSample = `openapi: 3.2.0
info:
  title: t
  description: |
    说明

    ## 场景
servers:
  - url: /v1
tags:
  - name: users
    description: |
      用户

      ## 登录
  # 商品的说明
  - name: products
    description: >
      商品
        # 缩进更深的行也是内容
      ## 下单
paths:
  /users:
    get:
      operationId: listUsers
      tags: [users]
      description: |
        列表
        # 标题
  /products:
    get:
      operationId: listProducts
      tags: [products]
components:
  schemas:
    User:
      type: object
      description: |
        用户
        ## 字段
    Product:
      type: object
      description: |
        商品
        ## 字段
`

func TestParse_BlockScalarEndingWithHeading(t *testing.T) {
	d, err := Parse([]byte(headingSample))
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Text(d.TagDefs["users"]); !strings.HasSuffix(got, "      ## 登录") {
		t.Errorf("users 的 tag 定义应包含描述末行的标题：\n%s", got)
	}
	if got := d.Text(d.TagDefs["products"]); !strings.HasPrefix(got, "  # 商品的说明\n  - name: products") || !strings.HasSuffix(got, "      ## 下单") {
		t.Errorf("products 的 tag 定义应从真正的注释开始、到描述末行的标题结束：\n%s", got)
	}
	if got := d.Text(d.Operations[0].Range); !strings.HasSuffix(got, "        # 标题") {
		t.Errorf("listUsers 的范围应包含描述末行：\n%s", got)
	}
	if got := d.Text(d.Paths["/products"]); !strings.HasPrefix(got, "  /products:") {
		t.Errorf("/products 的范围不应包含上一个操作描述的末行：\n%s", got)
	}
	if got := d.Text(d.Schemas["Product"]); !strings.HasPrefix(got, "    Product:") || !strings.HasSuffix(got, "        ## 字段") {
		t.Errorf("Product 的范围不对：\n%s", got)
	}
	if got := d.Text(d.Schemas["User"]); !strings.HasSuffix(got, "        ## 字段") || strings.Contains(got, "Product") {
		t.Errorf("User 的范围不对：\n%s", got)
	}
	if d.SectionEnd["tags"] != 21 || d.SectionEnd["paths"] != 33 || d.SectionEnd["schemas"] != 45 {
		t.Errorf("SectionEnd = %v，各段末行是描述里的标题时应包含它", d.SectionEnd)
	}
	if got := d.Delete([]Range{d.TagDefs["products"]}); !strings.Contains(got, "      ## 登录\npaths:") {
		t.Errorf("删掉 products 后 users 描述的末行和 paths 之间不应残留或丢行：\n%s", got)
	}
}
