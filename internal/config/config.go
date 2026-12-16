// Package config 实现环境变量优先、可选 YAML 文件覆盖非敏感默认值的配置加载。
// Config 按关注点拆嵌套子结构，不挤成一个扁平 struct。
package config

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Config 是应用运行需要的全部配置。字段来自环境变量，`CONFIG_FILE`
// 指向的可选 YAML 文件可以覆盖非敏感默认值，环境变量优先级最高。
type Config struct {
	// AppEnv 只读，仅用于给日志/指标打环境标签，代码里不允许拿它做
	// if/switch 分支。
	AppEnv   string `yaml:"app_env"`
	LogLevel string `yaml:"log_level"`
	// InstanceID 是日志和指标 service_info 的 service_instance_id，区分同一服务的多个实例。默认取主机名；
	// 同一台机器上跑多个实例时必须分别设置。
	InstanceID string `yaml:"instance_id"`

	HTTP   HTTPConfig   `yaml:"http"`
	DB     DBConfig     `yaml:"db"`
	Redis  RedisConfig  `yaml:"redis"`
	CORS   CORSConfig   `yaml:"cors"`
	Argon2 Argon2Params `yaml:"argon2"`
	// Tracing 只在这里读导出地址；其余 OTEL_EXPORTER_OTLP_*（headers、超时）由 exporter 直接读环境变量。
	Tracing TracingConfig `yaml:"tracing"`
	Gateway GatewayConfig `yaml:"gateway"`
	LLM     LLMConfig     `yaml:"llm"`
	Source  *Source       `yaml:"-"`
}

// LLMConfig 是大模型服务（OpenAI 兼容的 Chat Completions）的基础设施配置：一个项目通常只有一个服务商账号，多个模块共用
// 同一个客户端（Infra.LLM）。BaseURL 为空时不启用。不提供超时：时限由调用方 ctx 的截止时间决定（internal/platform/llm）。
type LLMConfig struct {
	// BaseURL 含 API 前缀，如 https://ark.cn-beijing.volces.com/api/v3。
	BaseURL string `yaml:"base_url"`
	// APIKey 只从环境变量 LLM_API_KEY 读。
	APIKey string `yaml:"-"`
}

// GatewayConfig 是网关鉴权的基础设施配置（docs/agents/auth.md 的"网关鉴权"）。拆出去、没有 user 模块的服务也要
// 验证断言，所以公钥清单属于基础设施，不属于 user 模块。
type GatewayConfig struct {
	// AssertionPublicKeys 是 kid → 身份断言公钥（base64 的 SPKI DER，P-256），所有验证方用同一份，只从环境变量
	// GATEWAY_ASSERTION_PUBLIC_KEYS 读：签发方（user 模块）加载配置时读同一个变量，检查清单里有自己的公钥。
	// 为空时不验证断言，前台鉴权只能用会话中间件。
	AssertionPublicKeys map[string]string `yaml:"-"`
}

// TracingConfig 控制 trace 是否导出。不论是否导出，每个请求和任务都有 trace_id（见 internal/platform/tracing）。
type TracingConfig struct {
	// OTLPEndpoint 为空时不导出、不建立任何连接；设置后全量导出，由 Collector 做尾部采样。
	OTLPEndpoint string `yaml:"otlp_endpoint"`
}

// HTTPConfig 是 cmd/api 的 HTTP 服务器与安全/流量控制中间件配置。
type HTTPConfig struct {
	Addr string `yaml:"addr"`

	// BodyLimitBytes 是请求体大小上限，默认 2MB。
	BodyLimitBytes int64 `yaml:"body_limit_bytes"`
	// RequestTimeout 包在业务 handler 最内层。
	RequestTimeout time.Duration `yaml:"request_timeout"`

	// HSTSMaxAge 为 0 时关闭 HSTS（本地开发用 HTTP 时不该被强制跳转
	// HTTPS）；生产环境必须显式打开。
	HSTSMaxAge time.Duration `yaml:"hsts_max_age"`

	// TrustedProxy 为 true 时用 echo.ExtractIPFromXFFHeader()（信任回环
	// 地址和内网网段发来的 X-Forwarded-For，适配"反代跟服务在同一个内网/
	// 同一台机器"这类最常见的部署拓扑）；为 false 时用
	// echo.ExtractIPDirect()，完全不信任请求头。这个值不能凭感觉猜，
	// 必须匹配真实部署拓扑——反代来自公网 IP 段这类更复杂的拓扑需要在
	// server.go 里换成 echo.TrustIPRange 显式指定信任网段。
	TrustedProxy bool `yaml:"trusted_proxy"`

	// ShutdownDrain 是收到停止信号后继续服务的排空期，期间响应带 Connection: close、/readyz 返回 503，
	// 让前面的网关摘掉这个实例、关掉连接，再优雅关闭。默认 0（立即优雅关闭）；网关后的多实例部署
	// 必须大于网关 upstream 的 keepalive_timeout 至少 1 秒（见 docs/agents/deploy-ci.md）。
	ShutdownDrain time.Duration `yaml:"shutdown_drain"`

	// SocketActivation 为 true 时前台、后台端口不自己绑定，而是继承 systemd 按 socket activation 传来的监听 socket
	// （按地址认领：Addr、AdminAddr），由轮流上线的实例共享；初始化和依赖检查完成后向 systemd 发 READY=1。此时这两个
	// 地址必须写成 IP:端口，用于认领继承的 socket（见 docs/agents/deploy-ci.md 的"裸机发布"）。
	SocketActivation bool `yaml:"socket_activation"`

	// GlobalRateLimit 是按 IP 的全局限流，单位：次/秒。
	GlobalRateLimitPerSecond float64 `yaml:"global_rate_limit_per_second"`

	// InternalAddr 是 /healthz、/metrics（cmd/worker 场景）监听的内部
	// 端口，不发布到宿主机。
	InternalAddr string `yaml:"internal_addr"`

	// APIInternalAddr 是 api 内部端口的监听地址（网关调用的会话校验等，见 httpserver.NewInternalAPI），为空时不启动。
	// 不能复用 InternalAddr：worker 用它，同一台机器上 api 和 worker 会冲突。
	APIInternalAddr string `yaml:"api_internal_addr"`

	// AdminAddr 是后台 server 的监听地址，为空时不启动后台 server。它和 Addr
	// 是两个独立的 Echo 实例：可以只绑内网或 localhost，公网入口上没有 /admin/v1。
	AdminAddr string `yaml:"admin_addr"`
	// AdminOrigin 是后台前端的 origin（如 https://admin.example.com），配置了
	// AdminAddr 时必填：后台会话用 cookie，写请求的 Origin 必须等于它。
	AdminOrigin string `yaml:"admin_origin"`

	// PublicBaseURL 是前台 API 的公开 origin（如 https://api.example.com）：浏览器登录的回调地址由它拼出，前台会话 cookie
	// 的名字由它的协议决定（httpserver.SessionCookieFrom）。有前台登录时必填（前台 server 有识别器时没配拒绝启动）。
	PublicBaseURL string `yaml:"public_base_url"`
	// SessionCookieOrigins 是 Web 前端的 origin：这些 origin 的登录请求经 httpOnly cookie 交付会话令牌，cookie 凭据的写请求
	// 也只接受这些 Origin。没有 Web 端（只有 App、小程序）时为空。
	SessionCookieOrigins []string `yaml:"session_cookie_origins"`

	// InsecureOrigins 逐个列出允许走明文 HTTP 的 origin（见 IsInsecureOrigin），给没有证书的测试环境用：这些 origin
	// 下发的会话 cookie 不带 Secure。没列进来的明文 origin、列了却没有配置用到的项，都让启动失败（Source.Finish），
	// 生产环境要误用，得同时把 origin 配成 http:// 并把它写进这里。
	InsecureOrigins []string `yaml:"insecure_origins"`

	// APIDocsEnabled 控制要不要挂 /docs（Redoc）和 spec 原文（前台 /openapi.yaml、后台 /admin.yaml）
	// 这组只读文档路由。默认关闭，漏配时不会意外挂出文档；本地开发（.env.example、docker-compose）
	// 和测试环境显式打开，生产环境保持关闭（见 docs/agents/deploy-ci.md）。
	APIDocsEnabled bool `yaml:"api_docs_enabled"`
}

// DBConfig 是 Postgres 连接池配置。默认值是可以直接跑起来的起点，不是
// 最终生产数值——真实并发量、Postgres 实例规格都会影响最终该配多少。
type DBConfig struct {
	DSN               string        `yaml:"dsn"`
	MinConns          int32         `yaml:"min_conns"`
	MaxConns          int32         `yaml:"max_conns"`
	MaxConnLifetime   time.Duration `yaml:"max_conn_lifetime"`
	HealthCheckPeriod time.Duration `yaml:"health_check_period"`
}

// RedisConfig 的 Addr 为空时不连 Redis：缓存退回 Noop、限流按进程内存计数。
type RedisConfig struct {
	Addr     string `yaml:"addr"`
	Password string `yaml:"password"`
}

// Argon2Params 对应 argon2id.Params，显式写进配置而不是隐式依赖库默认
// 值——这个值直接决定暴力破解一次哈希要多少内存和时间。
type Argon2Params struct {
	MemoryKiB   uint32 `yaml:"memory_kib"`
	Iterations  uint32 `yaml:"iterations"`
	Parallelism uint8  `yaml:"parallelism"`
	SaltLength  uint32 `yaml:"salt_length"`
	KeyLength   uint32 `yaml:"key_length"`
}

// CORSConfig 的 AllowOrigins 必须显式列出信任域名，不用 "*"。
type CORSConfig struct {
	AllowOrigins []string `yaml:"allow_origins"`
}

// Load 按"环境变量 > 可选 YAML 文件 > 默认值"的优先级加载配置。
// CONFIG_FILE 指向的文件不存在/必需字段缺失时必须直接报错退出，不能
// 静默退化——配置来源被显式指定就必须真的生效。
func Load() (*Config, error) {
	cfg := defaults()
	src, err := loadSource()
	if err != nil {
		return nil, err
	}
	cfg.Source = src
	for _, section := range []struct {
		name string
		out  any
	}{
		{"app_env", &cfg.AppEnv},
		{"log_level", &cfg.LogLevel},
		{"instance_id", &cfg.InstanceID},
		{"http", &cfg.HTTP},
		{"db", &cfg.DB},
		{"redis", &cfg.Redis},
		{"cors", &cfg.CORS},
		{"argon2", &cfg.Argon2},
		{"llm", &cfg.LLM},
	} {
		if err := src.Section(section.name, section.out); err != nil {
			return nil, err
		}
	}
	if err := applyEnvOverrides(cfg); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if cfg.InstanceID == "" {
		cfg.InstanceID, _ = os.Hostname()
	}
	if err := validate(cfg); err != nil {
		return nil, err
	}
	src.setInsecureOrigins(cfg.HTTP.InsecureOrigins)
	if err := src.CheckInsecureOrigin("HTTP_ADMIN_ORIGIN", cfg.HTTP.AdminOrigin); err != nil {
		return nil, err
	}
	// 会话 cookie 由 HTTP_PUBLIC_BASE_URL 下发：明文时必须登记在 HTTP_INSECURE_ORIGINS（cookie 随之不带 Secure）。
	if err := src.CheckInsecureOrigin("HTTP_PUBLIC_BASE_URL", cfg.HTTP.PublicBaseURL); err != nil {
		return nil, err
	}
	return cfg, nil
}

// LoadDB 只加载迁移命令需要的数据库配置，不校验业务模块。数据库配置的解析与 Load 是同一条路径
// （配置段 db + applyDBEnv），只是不读其余部分。
func LoadDB() (DBConfig, error) {
	src, err := loadSource()
	if err != nil {
		return DBConfig{}, err
	}
	cfg := defaults().DB
	if err := src.Section("db", &cfg); err != nil {
		return DBConfig{}, err
	}
	if err := applyDBEnv(&cfg); err != nil {
		return DBConfig{}, fmt.Errorf("config: %w", err)
	}
	if cfg.DSN == "" {
		return DBConfig{}, fmt.Errorf("config: missing required env var(s): DB_DSN")
	}
	return cfg, nil
}

func defaults() *Config {
	return &Config{
		AppEnv:   "development",
		LogLevel: "info",
		HTTP: HTTPConfig{
			Addr:                     ":8080",
			BodyLimitBytes:           2 * 1024 * 1024,
			RequestTimeout:           10 * time.Second,
			HSTSMaxAge:               0,
			TrustedProxy:             false,
			GlobalRateLimitPerSecond: 20,
			InternalAddr:             ":9090",
			APIDocsEnabled:           false,
		},
		DB: DBConfig{
			MinConns:          2,
			MaxConns:          25,
			MaxConnLifetime:   time.Hour,
			HealthCheckPeriod: time.Minute,
		},
		Argon2: Argon2Params{
			MemoryKiB:   64 * 1024,
			Iterations:  1,
			Parallelism: 2,
			SaltLength:  16,
			KeyLength:   32,
		},
	}
}

// applyEnvOverrides 让环境变量成为优先级最高的配置来源——即使
// CONFIG_FILE 已经覆盖过默认值，环境变量仍然可以再覆盖一次。返回的
// error 汇总了所有解析失败的字段（用 errors.Join，不是遇到第一个就
// 提前退出）——一次性把所有配错的环境变量都报出来，不用改一个、
// 重新启动一次、再发现下一个。
func applyEnvOverrides(cfg *Config) error {
	setString(&cfg.AppEnv, "APP_ENV")
	setString(&cfg.LogLevel, "LOG_LEVEL")
	setString(&cfg.InstanceID, "INSTANCE_ID")
	setString(&cfg.HTTP.Addr, "HTTP_ADDR")
	setString(&cfg.HTTP.InternalAddr, "HTTP_INTERNAL_ADDR")
	setString(&cfg.HTTP.AdminAddr, "HTTP_ADMIN_ADDR")
	setString(&cfg.HTTP.APIInternalAddr, "HTTP_API_INTERNAL_ADDR")
	setString(&cfg.HTTP.AdminOrigin, "HTTP_ADMIN_ORIGIN")
	setStringSlice(&cfg.HTTP.InsecureOrigins, "HTTP_INSECURE_ORIGINS")
	setString(&cfg.HTTP.PublicBaseURL, "HTTP_PUBLIC_BASE_URL")
	setStringSlice(&cfg.HTTP.SessionCookieOrigins, "HTTP_SESSION_COOKIE_ORIGINS")
	setStringSlice(&cfg.CORS.AllowOrigins, "CORS_ALLOW_ORIGINS")
	setString(&cfg.Redis.Addr, "REDIS_ADDR")
	setString(&cfg.Redis.Password, "REDIS_PASSWORD")
	setString(&cfg.Tracing.OTLPEndpoint, "OTEL_EXPORTER_OTLP_ENDPOINT")
	setString(&cfg.LLM.BaseURL, "LLM_BASE_URL")
	setString(&cfg.LLM.APIKey, "LLM_API_KEY")
	return errors.Join(
		setInt64(&cfg.HTTP.BodyLimitBytes, "HTTP_BODY_LIMIT_BYTES"),
		setDuration(&cfg.HTTP.RequestTimeout, "HTTP_REQUEST_TIMEOUT"),
		setDuration(&cfg.HTTP.HSTSMaxAge, "HTTP_HSTS_MAX_AGE"),
		setDuration(&cfg.HTTP.ShutdownDrain, "HTTP_SHUTDOWN_DRAIN"),
		setBool(&cfg.HTTP.TrustedProxy, "HTTP_TRUSTED_PROXY"),
		setBool(&cfg.HTTP.SocketActivation, "HTTP_SOCKET_ACTIVATION"),
		setBool(&cfg.HTTP.APIDocsEnabled, "HTTP_API_DOCS_ENABLED"),
		setFloat64(&cfg.HTTP.GlobalRateLimitPerSecond, "HTTP_GLOBAL_RATE_LIMIT_PER_SECOND"),
		applyDBEnv(&cfg.DB),
		setUint32(&cfg.Argon2.MemoryKiB, "ARGON2_MEMORY_KIB"),
		setUint32(&cfg.Argon2.Iterations, "ARGON2_ITERATIONS"),
		setUint8(&cfg.Argon2.Parallelism, "ARGON2_PARALLELISM"),
		setStringMap(&cfg.Gateway.AssertionPublicKeys, "GATEWAY_ASSERTION_PUBLIC_KEYS"),
	)
}

// applyDBEnv 是数据库配置的环境变量覆盖，Load 与 LoadDB 共用。
func applyDBEnv(db *DBConfig) error {
	setString(&db.DSN, "DB_DSN")
	return errors.Join(
		setInt32(&db.MinConns, "DB_MIN_CONNS"),
		setInt32(&db.MaxConns, "DB_MAX_CONNS"),
		setDuration(&db.MaxConnLifetime, "DB_MAX_CONN_LIFETIME"),
		setDuration(&db.HealthCheckPeriod, "DB_HEALTH_CHECK_PERIOD"),
	)
}

// validate 校验所有必需字段非空。缺哪个就报"missing FOO env var"这类
// 明确错误直接让启动失败，不能让零值静默流过去。
func validate(cfg *Config) error {
	var missing []string
	if cfg.DB.DSN == "" {
		missing = append(missing, "DB_DSN")
	}
	if len(cfg.CORS.AllowOrigins) == 0 {
		missing = append(missing, "CORS_ALLOW_ORIGINS")
	}
	if cfg.HTTP.AdminAddr != "" && cfg.HTTP.AdminOrigin == "" {
		missing = append(missing, "HTTP_ADMIN_ORIGIN（配置了 HTTP_ADMIN_ADDR 时必填）")
	}
	if len(missing) > 0 {
		return fmt.Errorf("config: missing required env var(s): %s", strings.Join(missing, ", "))
	}

	// ARGON2_ITERATIONS/ARGON2_PARALLELISM 被手滑设成 0 时，
	// golang.org/x/crypto/argon2 会在第一次真正调用哈希时 panic
	// （"number of rounds too small"/"parallelism degree too low"）——
	// 那时候已经是运行期，会被 Recover 中间件接住变成每个
	// 需要哈希密码的请求（员工登录、改密）的 500，而不是启动时就报错退出。这类配置错误必须
	// 在这里挡住，跟其它必需字段缺失是同一类"启动时就要炸出来"的要求。
	if cfg.Argon2.Iterations < 1 {
		return fmt.Errorf("config: ARGON2_ITERATIONS must be >= 1, got %d", cfg.Argon2.Iterations)
	}
	if cfg.Argon2.Parallelism < 1 {
		return fmt.Errorf("config: ARGON2_PARALLELISM must be >= 1, got %d", cfg.Argon2.Parallelism)
	}

	// 下面三项的零值或负数会让服务"看起来正常启动、健康检查也正常"，故障只在真实请求时暴露
	// （BodyLimit 让所有带 body 的写请求 413；限流额度和请求超时没有合理的零值），所以在启动时挡住。
	// 默认值只在 defaults() 一处，下游不再各自回落。
	if cfg.HTTP.BodyLimitBytes <= 0 {
		return fmt.Errorf("config: HTTP_BODY_LIMIT_BYTES must be > 0, got %d", cfg.HTTP.BodyLimitBytes)
	}
	if cfg.HTTP.GlobalRateLimitPerSecond <= 0 {
		return fmt.Errorf("config: HTTP_GLOBAL_RATE_LIMIT_PER_SECOND must be > 0, got %v", cfg.HTTP.GlobalRateLimitPerSecond)
	}
	if cfg.HTTP.RequestTimeout <= 0 {
		return fmt.Errorf("config: HTTP_REQUEST_TIMEOUT must be > 0, got %s", cfg.HTTP.RequestTimeout)
	}
	if cfg.HTTP.ShutdownDrain < 0 {
		return fmt.Errorf("config: HTTP_SHUTDOWN_DRAIN must be >= 0, got %s", cfg.HTTP.ShutdownDrain)
	}
	if cfg.HTTP.AdminAddr != "" && cfg.HTTP.AdminAddr == cfg.HTTP.Addr {
		return fmt.Errorf("config: HTTP_ADMIN_ADDR must differ from HTTP_ADDR (%q): the admin server is a separate listener", cfg.HTTP.Addr)
	}
	if a := cfg.HTTP.APIInternalAddr; a != "" && (a == cfg.HTTP.Addr || a == cfg.HTTP.AdminAddr) {
		return fmt.Errorf("config: HTTP_API_INTERNAL_ADDR (%q) must differ from HTTP_ADDR and HTTP_ADMIN_ADDR: it is a separate listener", a)
	}
	if cfg.HTTP.SocketActivation {
		addrs := []struct{ env, addr string }{
			{"HTTP_ADDR", cfg.HTTP.Addr}, {"HTTP_ADMIN_ADDR", cfg.HTTP.AdminAddr}, {"HTTP_API_INTERNAL_ADDR", cfg.HTTP.APIInternalAddr},
		}
		for _, a := range addrs {
			if a.addr == "" && a.env != "HTTP_ADDR" {
				continue
			}
			if !isIPPort(a.addr) {
				return fmt.Errorf("config: %s must be IP:port like 127.0.0.1:8080 when HTTP_SOCKET_ACTIVATION=true "+
					"(it is compared with the socket inherited from systemd), got %q", a.env, a.addr)
			}
		}
	}
	for _, o := range cfg.HTTP.InsecureOrigins {
		if !IsCanonicalOrigin(o) || !IsInsecureOrigin(o) {
			return fmt.Errorf("config: HTTP_INSECURE_ORIGINS lists only plain-HTTP origins that are not localhost, like "+
				"http://admin.test.example.com (lowercase, no default port, no path), got %q", o)
		}
	}
	if o := cfg.HTTP.PublicBaseURL; o != "" && !IsCanonicalOrigin(o) {
		return fmt.Errorf("config: HTTP_PUBLIC_BASE_URL must be a canonical origin like https://api.example.com "+
			"(lowercase scheme://host[:port], no default port, no path, no user info), got %q", o)
	}
	for _, o := range cfg.HTTP.SessionCookieOrigins {
		if !IsCanonicalOrigin(o) {
			return fmt.Errorf("config: HTTP_SESSION_COOKIE_ORIGINS entries must be exactly what browsers send as Origin, like "+
				"https://app.example.com (lowercase scheme://host[:port], no default port, no path, no user info), got %q", o)
		}
		if !slices.Contains(cfg.CORS.AllowOrigins, o) {
			return fmt.Errorf("config: HTTP_SESSION_COOKIE_ORIGINS entry %q must also be listed in CORS_ALLOW_ORIGINS: "+
				"browsers drop credentialed responses to origins CORS does not allow", o)
		}
	}
	if o := cfg.HTTP.AdminOrigin; o != "" && !IsCanonicalOrigin(o) {
		return fmt.Errorf("config: HTTP_ADMIN_ORIGIN must be exactly what browsers send as Origin, like https://admin.example.com "+
			"(lowercase scheme://host[:port], no default port, no path, no user info), got %q", o)
	}
	if e := cfg.Tracing.OTLPEndpoint; e != "" {
		if u, err := url.Parse(e); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("config: OTEL_EXPORTER_OTLP_ENDPOINT must be an OTLP/HTTP base URL like http://collector:4318, got %q",
				redactedURL(e))
		}
	}
	return validateLLM(cfg.LLM)
}

// validateLLM 拒绝只配了一半的大模型配置：只有地址时每次调用都 401，只有密钥时功能悄悄不启用。
func validateLLM(c LLMConfig) error {
	switch {
	case c.BaseURL == "" && c.APIKey == "":
		return nil
	case c.BaseURL == "":
		return errors.New("config: LLM_API_KEY is set but LLM_BASE_URL is empty")
	case c.APIKey == "":
		return errors.New("config: missing required env var(s): LLM_API_KEY（配置了 LLM_BASE_URL 时必填）")
	}
	// 请求地址是 BaseURL 拼上 /chat/completions，带查询串或 fragment 时拼出来的路径是错的。
	if u, err := url.Parse(c.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return fmt.Errorf("config: LLM_BASE_URL must be an http(s) URL with the API prefix and no query or fragment like "+
			"https://ark.cn-beijing.volces.com/api/v3, got %q", redactedURL(c.BaseURL))
	}
	return nil
}

func isIPPort(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	return err == nil && net.ParseIP(host) != nil && port != ""
}

// redactedURL 隐藏 URL 里可能带凭据的 userinfo、query 和 fragment，解析失败时整体隐藏。
func redactedURL(s string) string {
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return "***"
	}
	if u.User != nil {
		u.User = url.User("***")
	}
	if u.RawQuery != "" {
		u.RawQuery = "***"
	}
	u.ForceQuery = false
	if u.Fragment != "" {
		u.Fragment, u.RawFragment = "***", ""
	}
	return u.String()
}

// IsCanonicalOrigin 判断 o 是否和浏览器发送的 Origin 头逐字节相同。后台按字符串比较
// Origin，配成别的写法（大写、带默认端口、结尾斜杠、路径）时所有写请求都会被拒绝，
// 而读请求看起来一切正常。
func IsCanonicalOrigin(o string) bool {
	u, err := url.Parse(o)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return false
	}
	if (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80") {
		return false
	}
	return o == u.Scheme+"://"+strings.ToLower(u.Host)
}

// IsInsecureOrigin 判断 origin 是不是明文：http:// 且主机不是 localhost、127.0.0.1、::1。浏览器把这几个本机地址当作安全
// 上下文，Secure cookie 照常可用，本地开发不需要登记；其它明文 origin 下发的 cookie 不能带 Secure（浏览器不保存），
// 必须登记在 HTTP_INSECURE_ORIGINS（Source.CheckInsecureOrigin）。
func IsInsecureOrigin(o string) bool {
	u, err := url.Parse(o)
	if err != nil || u.Scheme != "http" {
		return false
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return false
	}
	return true
}

// Redacted 返回敏感字段脱敏成 "***" 的配置快照，供启动时打日志用。
func (c *Config) Redacted() map[string]any {
	return map[string]any{
		"app_env":                     c.AppEnv,
		"log_level":                   c.LogLevel,
		"instance_id":                 c.InstanceID,
		"http_addr":                   c.HTTP.Addr,
		"http_internal_addr":          c.HTTP.InternalAddr,
		"http_admin_addr":             c.HTTP.AdminAddr,
		"http_admin_origin":           c.HTTP.AdminOrigin,
		"http_insecure_origins":       c.HTTP.InsecureOrigins,
		"http_api_internal_addr":      c.HTTP.APIInternalAddr,
		"gateway_assertion_kids":      slices.Sorted(maps.Keys(c.Gateway.AssertionPublicKeys)),
		"cors_allow_origins":          c.CORS.AllowOrigins,
		"db_dsn":                      "***",
		"db_max_conns":                c.DB.MaxConns,
		"redis_addr":                  c.Redis.Addr,
		"redis_password":              redactedIfSet(c.Redis.Password),
		"http_shutdown_drain":         c.HTTP.ShutdownDrain.String(),
		"http_socket_activation":      c.HTTP.SocketActivation,
		"otel_exporter_otlp_endpoint": redactedURL(c.Tracing.OTLPEndpoint),
		"llm_base_url":                redactedURL(c.LLM.BaseURL),
		"llm_api_key":                 redactedIfSet(c.LLM.APIKey),
	}
}

func MergeRedacted(dst, src map[string]any) {
	for key, value := range src {
		dst[key] = value
	}
}

func redactedIfSet(s string) string {
	if s == "" {
		return ""
	}
	return "***"
}

func setString(dst *string, env string) {
	if v, ok := os.LookupEnv(env); ok {
		*dst = v
	}
}

func setStringSlice(dst *[]string, env string) {
	if v, ok := os.LookupEnv(env); ok {
		out := []string{}
		for p := range strings.SplitSeq(v, ",") {
			p = strings.TrimSpace(p)
			if p != "" {
				out = append(out, p)
			}
		}
		*dst = out
	}
}

// setStringMap 解析形如 "kid1:value1,kid2:value2" 的环境变量成 map[string]string（GATEWAY_ASSERTION_PUBLIC_KEYS 用这个
// 格式）。整个值为空时得到空 map；任何一项格式不对（没有冒号、键或值为空、
// 键重复）都返回错误：密钥轮换时写错一项会让那把密钥悄悄失效，启动时就要报出来。
func setStringMap(dst *map[string]string, env string) error {
	v, ok := os.LookupEnv(env)
	if !ok {
		return nil
	}
	out := make(map[string]string)
	for pair := range strings.SplitSeq(v, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		k, val, found := strings.Cut(pair, ":")
		k, val = strings.TrimSpace(k), strings.TrimSpace(val)
		if !found || k == "" || val == "" {
			return fmt.Errorf("config: %s: each entry must be key:value with both non-empty", env)
		}
		if _, dup := out[k]; dup {
			return fmt.Errorf("config: %s: duplicate key %q", env, k)
		}
		out[k] = val
	}
	*dst = out
	return nil
}

// 下面这些 setXxx 解析失败时都返回一个 error，不能像早期版本那样直接
// 吞掉——环境变量被显式设置但格式不对（比如 HTTP_HSTS_MAX_AGE 抄
// "31536000" 这种裸数字，忘了 time.Duration 要求带单位写成 "31536000s"）
// 曾经会静默保留旧值/默认值，Load() 照样返回 nil error，服务"看起来
// 正常启动"，实际上这个配置项根本没生效。跟必需字段缺失是同一类"配置
// 错误必须在启动时就炸出来"的要求。

func setBool(dst *bool, env string) error {
	v, ok := os.LookupEnv(env)
	if !ok {
		return nil
	}
	switch v {
	case "true", "1":
		*dst = true
	case "false", "0":
		*dst = false
	default:
		return fmt.Errorf("invalid %s=%q: must be true/false/1/0", env, v)
	}
	return nil
}

func setInt32(dst *int32, env string) error {
	v, ok := os.LookupEnv(env)
	if !ok {
		return nil
	}
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil {
		return fmt.Errorf("invalid %s=%q: %w", env, v, err)
	}
	*dst = int32(n)
	return nil
}

func setInt64(dst *int64, env string) error {
	v, ok := os.LookupEnv(env)
	if !ok {
		return nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid %s=%q: %w", env, v, err)
	}
	*dst = n
	return nil
}

func setUint32(dst *uint32, env string) error {
	v, ok := os.LookupEnv(env)
	if !ok {
		return nil
	}
	n, err := strconv.ParseUint(v, 10, 32)
	if err != nil {
		return fmt.Errorf("invalid %s=%q: %w", env, v, err)
	}
	*dst = uint32(n)
	return nil
}

func setUint8(dst *uint8, env string) error {
	v, ok := os.LookupEnv(env)
	if !ok {
		return nil
	}
	n, err := strconv.ParseUint(v, 10, 8)
	if err != nil {
		return fmt.Errorf("invalid %s=%q: %w", env, v, err)
	}
	*dst = uint8(n)
	return nil
}

func setFloat64(dst *float64, env string) error {
	v, ok := os.LookupEnv(env)
	if !ok {
		return nil
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return fmt.Errorf("invalid %s=%q: %w", env, v, err)
	}
	*dst = n
	return nil
}

func setDuration(dst *time.Duration, env string) error {
	v, ok := os.LookupEnv(env)
	if !ok {
		return nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fmt.Errorf("invalid %s=%q: %w", env, v, err)
	}
	*dst = d
	return nil
}
