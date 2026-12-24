package httpserver

import (
	"cmp"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/labstack/echo/v5"

	"app.local/internal/kit/errs"
)

// 请求里的字符串最终会作为 SQL 参数写进或查询 Postgres，而 Postgres 的 text 存不了 NUL、也不接受非法 UTF-8（22021），
// 到了数据库就是 500。所以在入口统一拒绝：请求体由 storableBinder 在绑定后逐层检查，路径和查询参数由 storableURL 检查。
// 这里只拦数据库存不了的字符；其它控制字符要不要允许是各模块的业务规则。

func storable(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func errUnstorable(where string) error {
	return errs.New(errs.KindInvalid, "invalid_request", "invalid request: "+where+": contains NUL or invalid UTF-8")
}

// storableBinder 在 echo 默认绑定之后检查绑定结果里的每个字符串。
type storableBinder struct {
	echo.DefaultBinder
}

func (b *storableBinder) Bind(c *echo.Context, target any) error {
	if err := b.DefaultBinder.Bind(c, target); err != nil {
		return err
	}
	if field, ok := unstorableField(reflect.ValueOf(target), ""); ok {
		return errUnstorable(cmp.Or(field, "body"))
	}
	return nil
}

// unstorableField 返回第一个存不进 Postgres 的字符串所在的 JSON 字段路径。
func unstorableField(v reflect.Value, path string) (string, bool) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return "", false
		}
		return unstorableField(v.Elem(), path)
	case reflect.String:
		return path, !storable(v.String())
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
			return "", false // []byte 是二进制，不当文本
		}
		for i := range v.Len() {
			if field, bad := unstorableField(v.Index(i), path); bad {
				return field, true
			}
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			if field, bad := unstorableField(iter.Key(), path); bad {
				return field, true
			}
			if field, bad := unstorableField(iter.Value(), path); bad {
				return field, true
			}
		}
	case reflect.Struct:
		t := v.Type()
		for i := range t.NumField() {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "" || name == "-" {
				name = f.Name
			}
			child := name
			if f.Anonymous && f.Tag.Get("json") == "" {
				child = path
			} else if path != "" {
				child = path + "." + name
			}
			if field, bad := unstorableField(v.Field(i), child); bad {
				return field, true
			}
		}
	}
	return "", false
}

// storableURL 拒绝路径或查询参数里存不进 Postgres 的字符（解码之后检查）。
func storableURL(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		u := c.Request().URL
		if !storable(u.Path) {
			return errUnstorable("path")
		}
		for key, values := range u.Query() {
			if !storable(key) {
				return errUnstorable("query")
			}
			for _, value := range values {
				if !storable(value) {
					return errUnstorable(key)
				}
			}
		}
		return next(c)
	}
}
