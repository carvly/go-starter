package channel

import (
	"fmt"
	"strings"

	"app.local/internal/config"
)

// envVar 是渠道的一个环境变量：读到配置的哪个字段、是不是密钥。每个渠道一张表，读取（loadEnv）、"全部没配"的判断和启动
// 日志的脱敏（redactEnv）都由它驱动，加一个配置项只改表和配置结构体。
type envVar[C any] struct {
	name   string
	field  func(*C) any
	secret bool
}

func envNames[C any](vars []envVar[C]) []string {
	names := make([]string, len(vars))
	for i, e := range vars {
		names[i] = e.name
	}
	return names
}

func loadEnv[C any](src *config.Source, vars []envVar[C], cfg *C) error {
	for _, e := range vars {
		if err := src.Env(e.name, e.field(cfg)); err != nil {
			return err
		}
	}
	return nil
}

// redactEnv 是启动日志的配置快照（键是小写的环境变量名，密钥脱敏）和"有没有配置任何一项"。
func redactEnv[C any](vars []envVar[C], cfg *C) (map[string]any, bool) {
	redacted, anySet := map[string]any{}, false
	for _, e := range vars {
		v, set := envValue(e.field(cfg))
		anySet = anySet || set
		if e.secret && set {
			v = "******"
		}
		redacted[strings.ToLower(e.name)] = v
	}
	return redacted, anySet
}

// envValue 是配置字段的值和它有没有配置（*string、*[]string 或 *map[string]string）。
func envValue(field any) (any, bool) {
	switch v := field.(type) {
	case *string:
		return *v, *v != ""
	case *[]string:
		return *v, len(*v) > 0
	case *map[string]string:
		return *v, len(*v) > 0
	}
	panic(fmt.Sprintf("channel: unsupported config field %T", field))
}
