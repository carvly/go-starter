package httpserver

import (
	"net/http"
	"regexp"
	"slices"

	"uuid"

	"app.local/internal/kit/clientenv"
)

// 客户端自报的请求头，约定见 docs/agents/http.md 的"客户端请求头"。
const (
	HeaderClientPlatform = "X-Client-Platform"
	HeaderClientOS       = "X-Client-OS"
	HeaderClientVersion  = "X-Client-Version"
	HeaderInstallationID = "X-Installation-Id"
	// HeaderIdempotencyKey 是不能重复执行的写接口（如下单）要求的请求头，在 spec 里声明为操作的参数。
	HeaderIdempotencyKey = "Idempotency-Key"
)

var (
	clientNamePattern    = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	clientVersionPattern = regexp.MustCompile(`^[0-9A-Za-z._+-]{1,32}$`)
	containers           = []string{clientenv.ContainerWeChat, clientenv.ContainerWeChatMiniprogram}
)

// ClientInfo 是客户端自报的端、系统、版本、安装 ID，和从 User-Agent 识别的网页容器。任何人都能伪造，只能用于日志、
// 展示、统计和选择支付方式，不能用于鉴权、限流豁免等安全判断；不进 span 属性（见 docs/agents/observability.md 的"tracing"）。
type ClientInfo struct {
	Platform string
	// OS 是客户端所在的系统（clientenv.OSes）：App 由端决定，其它端取 X-Client-OS。
	OS             string
	Version        string
	InstallationID string
	// Container 是网页所在的容器（clientenv.ContainerWeChat 等），只对网页端有值，不记进会话和日志。
	Container string
}

// ParseClientInfo 从请求头读取客户端信息，不合法的字段置空。
func ParseClientInfo(h http.Header) ClientInfo {
	platform := h.Get(HeaderClientPlatform)
	return ClientInfo{
		Platform:       platform,
		OS:             h.Get(HeaderClientOS),
		Version:        h.Get(HeaderClientVersion),
		InstallationID: h.Get(HeaderInstallationID),
		Container:      clientenv.Container(platform, h.Get("User-Agent")),
	}.Sanitized()
}

// Sanitized 规整客户端信息。端只检查格式（小写字母、数字和连字符），合法的端有哪些由使用方决定，新的端不需要改这里；
// 系统按 clientenv.ResolveOS 取统一词表里的值（App 由端决定）；容器只对网页端保留；version 是常见的版本号字符；安装 ID
// 是带连字符的 36 位 UUID，大小写都收（iOS 的 UUID().uuidString 是大写），统一转成小写，同一台设备在日志里只有一种写法。
func (c ClientInfo) Sanitized() ClientInfo {
	if !clientNamePattern.MatchString(c.Platform) {
		c.Platform = ""
	}
	c.OS = clientenv.ResolveOS(c.Platform, c.OS)
	if c.Platform != clientenv.PlatformWeb || !slices.Contains(containers, c.Container) {
		c.Container = ""
	}
	if !clientVersionPattern.MatchString(c.Version) {
		c.Version = ""
	}
	c.InstallationID = normalizeUUID(c.InstallationID)
	return c
}

// normalizeUUID 只接受带连字符的 36 位形式（uuid.Parse 还接受花括号、urn: 前缀和不带连字符的写法），返回小写；
// 不合法时返回空字符串。
func normalizeUUID(s string) string {
	if len(s) != 36 {
		return ""
	}
	u, err := uuid.Parse(s)
	if err != nil {
		return ""
	}
	return u.String()
}
