package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"app.local/internal/config"
)

func setRequiredEnv(t *testing.T) {
	t.Helper()
	t.Setenv("DB_DSN", "postgres://user:pass@localhost:5432/app")
	t.Setenv("CORS_ALLOW_ORIGINS", "https://example.com")
}

func TestLoad_MissingRequiredFields(t *testing.T) {
	_, err := config.Load()
	if err == nil {
		t.Fatal("Load() error = nil, want missing required fields error")
	}
}

func TestLoad_Argon2ParamsZero_Rejected(t *testing.T) {
	for _, env := range []string{"ARGON2_ITERATIONS", "ARGON2_PARALLELISM"} {
		t.Run(env, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv(env, "0")
			if _, err := config.Load(); err == nil {
				t.Fatalf("Load() error = nil, want %s=0 rejected", env)
			}
		})
	}
}

func TestLoad_BodyLimitBytesZero_Rejected(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("HTTP_BODY_LIMIT_BYTES", "0")
	if _, err := config.Load(); err == nil {
		t.Fatal("Load() error = nil, want HTTP_BODY_LIMIT_BYTES=0 rejected")
	}
}

func TestLoad_MalformedEnvVar_Rejected(t *testing.T) {
	t.Run("duration without unit", func(t *testing.T) {
		setRequiredEnv(t)
		t.Setenv("HTTP_HSTS_MAX_AGE", "31536000")
		if _, err := config.Load(); err == nil {
			t.Fatal("Load() error = nil, want malformed duration rejected")
		}
	})
	t.Run("multiple malformed vars are all reported", func(t *testing.T) {
		setRequiredEnv(t)
		t.Setenv("HTTP_HSTS_MAX_AGE", "31536000")
		t.Setenv("DB_MAX_CONNS", "not-a-number")
		_, err := config.Load()
		if err == nil || !strings.Contains(err.Error(), "HTTP_HSTS_MAX_AGE") || !strings.Contains(err.Error(), "DB_MAX_CONNS") {
			t.Fatalf("Load() error = %v, want both malformed vars", err)
		}
	})
}

func TestLoad_DefaultsAndRequiredFields(t *testing.T) {
	setRequiredEnv(t)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTP.Addr != ":8080" || cfg.HTTP.BodyLimitBytes != 2*1024*1024 || cfg.HTTP.APIDocsEnabled {
		t.Errorf("HTTP defaults = %+v", cfg.HTTP)
	}
	if cfg.DB.MinConns != 2 || cfg.DB.MaxConns != 25 {
		t.Errorf("DB defaults = %+v", cfg.DB)
	}
	if cfg.Argon2.MemoryKiB != 64*1024 {
		t.Errorf("Argon2.MemoryKiB = %d, want 65536", cfg.Argon2.MemoryKiB)
	}
	if len(cfg.CORS.AllowOrigins) != 1 || cfg.CORS.AllowOrigins[0] != "https://example.com" {
		t.Errorf("CORS = %v", cfg.CORS.AllowOrigins)
	}
}

func TestLoad_EnvOverridesDefaultAndConfigFile(t *testing.T) {
	setRequiredEnv(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("http:\n  addr: \":7070\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_FILE", path)
	t.Setenv("HTTP_ADDR", ":6060")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTP.Addr != ":6060" {
		t.Errorf("HTTP.Addr = %q, want :6060", cfg.HTTP.Addr)
	}
}

func TestLoad_ConfigFileNotFound(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("CONFIG_FILE", filepath.Join(t.TempDir(), "missing.yaml"))
	if _, err := config.Load(); err == nil {
		t.Fatal("Load() error = nil, want unreadable CONFIG_FILE rejected")
	}
}

func TestLoad_ConfigFileStrict_Rejected(t *testing.T) {
	cases := map[string]string{
		"未知字段": "http:\n  addr: \":7070\"\n  request_timout: 5s\n",
		"重复键":  "http:\n  addr: \":7070\"\n  addr: \":7071\"\n",
		"多文档":  "http:\n  addr: \":7070\"\n---\nhttp:\n  addr: \":7071\"\n",
		"空文件":  "",
		"只有注释": "# comment\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			setRequiredEnv(t)
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CONFIG_FILE", path)
			if _, err := config.Load(); err == nil {
				t.Fatal("Load() error = nil, want strict YAML error")
			}
		})
	}
}

func TestSource_FinishRejectsUnclaimedSection(t *testing.T) {
	setRequiredEnv(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("removed:\n  value: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_FILE", path)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Source.Finish(); err == nil || !strings.Contains(err.Error(), "removed") {
		t.Fatalf("Finish() error = %v, want unclaimed removed section", err)
	}
}

func TestLoadDB_OnlyRequiresDatabase(t *testing.T) {
	t.Setenv("DB_DSN", "postgres://user:pass@localhost:5432/app")
	cfg, err := config.LoadDB()
	if err != nil || cfg.DSN == "" {
		t.Fatalf("LoadDB = %+v, %v", cfg, err)
	}
}

func TestConfig_Redacted_HidesSecrets(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("REDIS_PASSWORD", "secret")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	redacted := cfg.Redacted()
	if redacted["db_dsn"] != "***" || redacted["redis_password"] != "***" {
		t.Errorf("Redacted = %v", redacted)
	}
}

func TestLoad_AdminServer(t *testing.T) {
	t.Run("默认不启动后台 server", func(t *testing.T) {
		setRequiredEnv(t)
		cfg, err := config.Load()
		if err != nil || cfg.HTTP.AdminAddr != "" {
			t.Fatalf("AdminAddr = %q, err = %v", cfg.HTTP.AdminAddr, err)
		}
	})
	t.Run("配置了地址必须配置 origin", func(t *testing.T) {
		setRequiredEnv(t)
		t.Setenv("HTTP_ADMIN_ADDR", "127.0.0.1:8081")
		if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "HTTP_ADMIN_ORIGIN") {
			t.Fatalf("Load() error = %v", err)
		}
	})
	t.Run("origin 必须规范", func(t *testing.T) {
		for _, origin := range []string{"https://admin.example.com/", "https://Admin.example.com", "https://admin.example.com:443"} {
			setRequiredEnv(t)
			t.Setenv("HTTP_ADMIN_ADDR", "127.0.0.1:8081")
			t.Setenv("HTTP_ADMIN_ORIGIN", origin)
			if _, err := config.Load(); err == nil {
				t.Errorf("HTTP_ADMIN_ORIGIN=%q 应被拒绝", origin)
			}
		}
	})
	t.Run("后台地址不能和前台相同", func(t *testing.T) {
		setRequiredEnv(t)
		t.Setenv("HTTP_ADDR", ":8080")
		t.Setenv("HTTP_ADMIN_ADDR", ":8080")
		t.Setenv("HTTP_ADMIN_ORIGIN", "https://admin.example.com")
		if _, err := config.Load(); err == nil {
			t.Fatal("相同地址应被拒绝")
		}
	})
}

func TestLoad_ShutdownDrain(t *testing.T) {
	setRequiredEnv(t)
	cfg, err := config.Load()
	if err != nil || cfg.HTTP.ShutdownDrain != 0 {
		t.Fatalf("默认排空期 = %v, err = %v, want 0", cfg.HTTP.ShutdownDrain, err)
	}
	t.Setenv("HTTP_SHUTDOWN_DRAIN", "6s")
	if cfg, err = config.Load(); err != nil || cfg.HTTP.ShutdownDrain != 6*time.Second {
		t.Fatalf("排空期 = %v, err = %v, want 6s", cfg.HTTP.ShutdownDrain, err)
	}
	t.Setenv("HTTP_SHUTDOWN_DRAIN", "-1s")
	if _, err := config.Load(); err == nil {
		t.Fatal("负的排空期应被拒绝")
	}
}

func TestLoad_TracingEndpoint(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:4318")
	cfg, err := config.Load()
	if err != nil || cfg.Tracing.OTLPEndpoint != "http://127.0.0.1:4318" {
		t.Fatalf("OTLPEndpoint = %q, err = %v", cfg.Tracing.OTLPEndpoint, err)
	}
}

func TestLoad_APIDocsEnabled_CanBeEnabledByEnv(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("HTTP_API_DOCS_ENABLED", "true")
	cfg, err := config.Load()
	if err != nil || !cfg.HTTP.APIDocsEnabled {
		t.Fatalf("APIDocsEnabled = %v, err = %v", cfg.HTTP.APIDocsEnabled, err)
	}
}

func TestLoad_DBMaxConnLifetimeEnv(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("DB_MAX_CONN_LIFETIME", "2h")
	cfg, err := config.Load()
	if err != nil || cfg.DB.MaxConnLifetime != 2*time.Hour {
		t.Fatalf("MaxConnLifetime = %v, err = %v", cfg.DB.MaxConnLifetime, err)
	}
}

// LoadDB 与 Load 共用数据库配置的解析：连接池参数的环境变量覆盖对 migrate 命令同样生效。
func TestLoadDB_HonorsPoolEnv(t *testing.T) {
	t.Setenv("DB_DSN", "postgres://user:pass@localhost:5432/app")
	t.Setenv("DB_MAX_CONNS", "7")
	t.Setenv("DB_MAX_CONN_LIFETIME", "5m")
	cfg, err := config.LoadDB()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxConns != 7 || cfg.MaxConnLifetime != 5*time.Minute {
		t.Fatalf("LoadDB = %+v, want MaxConns=7 MaxConnLifetime=5m", cfg)
	}
}

func TestLoad_RateLimitAndTimeoutMustBePositive(t *testing.T) {
	for _, env := range []string{"HTTP_GLOBAL_RATE_LIMIT_PER_SECOND", "HTTP_REQUEST_TIMEOUT"} {
		t.Run(env, func(t *testing.T) {
			t.Setenv("DB_DSN", "postgres://user:pass@localhost:5432/app")
			t.Setenv("CORS_ALLOW_ORIGINS", "https://example.com")
			value := "0"
			if env == "HTTP_REQUEST_TIMEOUT" {
				value = "0s"
			}
			t.Setenv(env, value)
			if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), env) {
				t.Fatalf("err = %v, want 提到 %s", err, env)
			}
		})
	}
}

func TestLoad_InstanceIDDefaultsToHostnameAndEnvOverrides(t *testing.T) {
	setRequiredEnv(t)
	host, _ := os.Hostname()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.InstanceID != host {
		t.Errorf("InstanceID = %q, want 主机名 %q", cfg.InstanceID, host)
	}

	t.Setenv("INSTANCE_ID", "api-b")
	cfg, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.InstanceID != "api-b" || cfg.Redacted()["instance_id"] != "api-b" {
		t.Errorf("InstanceID = %q, Redacted = %v", cfg.InstanceID, cfg.Redacted()["instance_id"])
	}
}

func TestLoad_OTLPEndpoint(t *testing.T) {
	t.Run("带凭据的地址在启动日志里脱敏", func(t *testing.T) {
		setRequiredEnv(t)
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "https://user:token@collector.example.com:4318")
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		got, _ := cfg.Redacted()["otel_exporter_otlp_endpoint"].(string)
		if strings.Contains(got, "token") || strings.Contains(got, "user") || !strings.Contains(got, "collector.example.com:4318") {
			t.Errorf("otel_exporter_otlp_endpoint = %q", got)
		}
	})
	t.Run("查询参数和 fragment 在启动日志里脱敏", func(t *testing.T) {
		setRequiredEnv(t)
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "https://collector.example.com/otlp?api_key=secret-key#frag-secret")
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		got, _ := cfg.Redacted()["otel_exporter_otlp_endpoint"].(string)
		if strings.Contains(got, "secret") || !strings.Contains(got, "collector.example.com/otlp") {
			t.Errorf("otel_exporter_otlp_endpoint = %q", got)
		}
	})
	for _, bad := range []string{"collector:4318", "grpc://collector:4317", "http://"} {
		t.Run("拒绝 "+bad, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", bad)
			if _, err := config.Load(); err == nil {
				t.Errorf("OTEL_EXPORTER_OTLP_ENDPOINT=%q 应在启动时报错", bad)
			}
		})
	}
}

// socket activation 时地址要和继承的 socket 逐个比对，必须写成 IP:端口；不开时照旧（":8080" 这类写法可用）。
func TestLoad_SocketActivationRequiresIPPort(t *testing.T) {
	setRequiredEnv(t)
	cfg, err := config.Load()
	if err != nil || cfg.HTTP.SocketActivation {
		t.Fatalf("默认 SocketActivation = %v, err = %v, want false", cfg.HTTP.SocketActivation, err)
	}
	t.Setenv("HTTP_SOCKET_ACTIVATION", "true")
	t.Setenv("HTTP_ADDR", "127.0.0.1:8080")
	if cfg, err = config.Load(); err != nil || !cfg.HTTP.SocketActivation {
		t.Fatalf("SocketActivation = %v, err = %v", cfg.HTTP.SocketActivation, err)
	}
	for _, tc := range []struct{ env, value string }{
		{"HTTP_ADDR", ":8080"},
		{"HTTP_ADDR", "localhost:8080"},
		{"HTTP_ADMIN_ADDR", ":8081"},
	} {
		t.Run(tc.env, func(t *testing.T) {
			t.Setenv(tc.env, tc.value)
			t.Setenv("HTTP_ADMIN_ORIGIN", "https://admin.example.com")
			_, err := config.Load()
			if err == nil || !strings.Contains(err.Error(), tc.env+" must be IP:port") {
				t.Fatalf("err = %v, want %s 被拒绝", err, tc.env)
			}
		})
	}
}

// kid:secret 列表写错一项时启动失败：悄悄丢掉那一项会让轮换中的旧密钥失效。
func TestSourceEnv_StringMapRejectsMalformedEntries(t *testing.T) {
	src := config.NewSource()
	for _, v := range []string{"old-1secret", "old-1:", ":secret", "a:1,a:2", "a:1, b"} {
		t.Setenv("TEST_STRING_MAP", v)
		var m map[string]string
		if err := src.Env("TEST_STRING_MAP", &m); err == nil || !strings.Contains(err.Error(), "TEST_STRING_MAP") {
			t.Errorf("Env(%q) error = %v, want 写明变量名的错误", v, err)
		}
	}
	t.Setenv("TEST_STRING_MAP", " a : 1 ,, b:2 ")
	var m map[string]string
	if err := src.Env("TEST_STRING_MAP", &m); err != nil || len(m) != 2 || m["a"] != "1" || m["b"] != "2" {
		t.Errorf("Env = %v, %v, want map[a:1 b:2]", m, err)
	}
	t.Setenv("TEST_STRING_MAP", "")
	if err := src.Env("TEST_STRING_MAP", &m); err != nil || len(m) != 0 {
		t.Errorf("空值 = %v, %v, want 空 map", m, err)
	}
}

func TestLoad_GatewayAndAPIInternalAddr(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("GATEWAY_ASSERTION_PUBLIC_KEYS", "k1:AAAA, k2:BBBB")
	t.Setenv("HTTP_API_INTERNAL_ADDR", "127.0.0.1:8082")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Gateway.AssertionPublicKeys) != 2 || cfg.Gateway.AssertionPublicKeys["k2"] != "BBBB" || cfg.HTTP.APIInternalAddr != "127.0.0.1:8082" {
		t.Errorf("Gateway = %+v, APIInternalAddr = %q", cfg.Gateway, cfg.HTTP.APIInternalAddr)
	}
	if kids := cfg.Redacted()["gateway_assertion_kids"]; len(kids.([]string)) != 2 {
		t.Errorf("启动快照应列出 kid：%v", kids)
	}
}

func TestLoad_APIInternalAddrRejected(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"与前台相同":                      {"HTTP_ADDR": "127.0.0.1:8080", "HTTP_API_INTERNAL_ADDR": "127.0.0.1:8080"},
		"socket activation 不是 IP:端口": {"HTTP_ADDR": "127.0.0.1:8080", "HTTP_SOCKET_ACTIVATION": "true", "HTTP_API_INTERNAL_ADDR": ":8082"},
		"公钥清单格式不对":                   {"GATEWAY_ASSERTION_PUBLIC_KEYS": "k1"},
	} {
		t.Run(name, func(t *testing.T) {
			setRequiredEnv(t)
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, err := config.Load(); err == nil {
				t.Error("Load() error = nil")
			}
		})
	}
}

// 明文 origin（http:// 且不是本机地址）的会话 cookie 不带 Secure：只有逐个登记在 HTTP_INSECURE_ORIGINS 时才允许，
// 登记了却没用到的项也拒绝，生产环境要误用得同时写错两处。
func TestInsecureOrigins(t *testing.T) {
	t.Run("IsInsecureOrigin：只有 http 且不是本机地址", func(t *testing.T) {
		for origin, want := range map[string]bool{
			"http://admin.test.example.com": true,
			"http://10.0.0.5:8081":          true,
			"https://admin.example.com":     false,
			"http://localhost:8081":         false,
			"http://127.0.0.1:8081":         false,
			"http://[::1]:8081":             false,
			"":                              false,
		} {
			if got := config.IsInsecureOrigin(origin); got != want {
				t.Errorf("IsInsecureOrigin(%q) = %v, want %v", origin, got, want)
			}
		}
	})
	admin := func(t *testing.T, origin string) {
		t.Helper()
		setRequiredEnv(t)
		t.Setenv("HTTP_ADMIN_ADDR", "127.0.0.1:8081")
		t.Setenv("HTTP_ADMIN_ORIGIN", origin)
	}
	t.Run("明文的后台 origin 没登记：启动失败", func(t *testing.T) {
		admin(t, "http://admin.test.example.com")
		if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "HTTP_INSECURE_ORIGINS") {
			t.Fatalf("Load() error = %v, want HTTP_INSECURE_ORIGINS required", err)
		}
	})
	t.Run("登记了：启动成功，Finish 通过", func(t *testing.T) {
		admin(t, "http://admin.test.example.com")
		t.Setenv("HTTP_INSECURE_ORIGINS", "http://admin.test.example.com")
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		if err := cfg.Source.Finish(); err != nil {
			t.Fatalf("Finish() = %v", err)
		}
	})
	t.Run("本机地址不用登记", func(t *testing.T) {
		admin(t, "http://localhost:8081")
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		if err := cfg.Source.Finish(); err != nil {
			t.Fatalf("Finish() = %v", err)
		}
	})
	t.Run("名单只能是明文、规范的非本机 origin", func(t *testing.T) {
		for _, bad := range []string{"https://admin.example.com", "http://localhost:8081", "http://Admin.test.com", "http://a.test/"} {
			admin(t, "https://admin.example.com")
			t.Setenv("HTTP_INSECURE_ORIGINS", bad)
			if _, err := config.Load(); err == nil {
				t.Errorf("HTTP_INSECURE_ORIGINS=%q 应被拒绝", bad)
			}
		}
	})
	t.Run("登记了但没有配置用到（如测试配置复制到 https 的环境）：Finish 失败", func(t *testing.T) {
		admin(t, "https://admin.example.com")
		t.Setenv("HTTP_INSECURE_ORIGINS", "http://admin.test.example.com")
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		if err := cfg.Source.Finish(); err == nil || !strings.Contains(err.Error(), "http://admin.test.example.com") {
			t.Fatalf("Finish() = %v, want unused insecure origin rejected", err)
		}
	})
	t.Run("前台公开地址：明文要登记，地址和 cookie 来源名单都要是规范的 origin", func(t *testing.T) {
		setRequiredEnv(t)
		t.Setenv("HTTP_PUBLIC_BASE_URL", "http://api.test.example.com")
		if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "HTTP_PUBLIC_BASE_URL") {
			t.Fatalf("Load() error = %v, want plain-HTTP HTTP_PUBLIC_BASE_URL rejected", err)
		}
		t.Setenv("HTTP_INSECURE_ORIGINS", "http://api.test.example.com")
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		if err := cfg.Source.Finish(); err != nil {
			t.Fatalf("登记的项已被 HTTP_PUBLIC_BASE_URL 用到，Finish 应通过：%v", err)
		}
		for env, bad := range map[string]string{
			"HTTP_PUBLIC_BASE_URL":        "https://api.example.com/",
			"HTTP_SESSION_COOKIE_ORIGINS": "https://app.example.com,https://App.example.com",
		} {
			setRequiredEnv(t)
			t.Setenv("HTTP_INSECURE_ORIGINS", "")
			t.Setenv("HTTP_PUBLIC_BASE_URL", "https://api.example.com")
			t.Setenv(env, bad)
			if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), env) {
				t.Errorf("%s=%q error = %v, want rejected", env, bad, err)
			}
		}
	})
	t.Run("cookie 来源名单的每一项都要在 CORS_ALLOW_ORIGINS 里", func(t *testing.T) {
		setRequiredEnv(t)
		t.Setenv("HTTP_PUBLIC_BASE_URL", "https://api.example.com")
		t.Setenv("HTTP_SESSION_COOKIE_ORIGINS", "https://app.example.com")
		if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "CORS_ALLOW_ORIGINS") {
			t.Fatalf("Load() error = %v, want cookie origin missing from CORS rejected", err)
		}
		t.Setenv("CORS_ALLOW_ORIGINS", "https://example.com,https://app.example.com")
		if _, err := config.Load(); err != nil {
			t.Fatalf("Load() = %v", err)
		}
	})
	t.Run("模块的 origin 经 Source 检查，同样计入用到", func(t *testing.T) {
		src := config.NewSourceWithInsecureOrigins("http://api.test.example.com")
		if err := src.CheckInsecureOrigin("EXAMPLE_PUBLIC_BASE_URL", "http://other.test.example.com"); err == nil {
			t.Error("未登记的明文 origin 应被拒绝")
		}
		if err := src.Finish(); err == nil {
			t.Error("登记的项还没用到，Finish 应失败")
		}
		if err := src.CheckInsecureOrigin("EXAMPLE_PUBLIC_BASE_URL", "http://api.test.example.com"); err != nil {
			t.Fatal(err)
		}
		if err := src.Finish(); err != nil {
			t.Fatalf("Finish() = %v", err)
		}
		if err := config.NewSource().CheckInsecureOrigin("EXAMPLE_PUBLIC_BASE_URL", "https://api.example.com"); err != nil {
			t.Fatalf("https 不需要登记：%v", err)
		}
	})
}

// 大模型配置：地址为空时不启用；地址和密钥只配一个、地址不是 http(s) 时拒绝启动；密钥只从环境变量读，快照里脱敏。
func TestLoad_LLM(t *testing.T) {
	setRequiredEnv(t)
	cfg, err := config.Load()
	if err != nil || cfg.LLM.BaseURL != "" {
		t.Fatalf("默认不启用：%+v, %v", cfg.LLM, err)
	}
	for name, env := range map[string][2]string{
		"只有地址":       {"https://ark.cn-beijing.volces.com/api/v3", ""},
		"只有密钥":       {"", "sk-secret"},
		"不是 http(s)": {"ftp://llm.example.com/v1", "sk-secret"},
		"相对地址":       {"/api/v3", "sk-secret"},
		"带查询串":       {"https://llm.example.com/v1?key=x", "sk-secret"},
		"带 fragment": {"https://llm.example.com/v1#x", "sk-secret"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("LLM_BASE_URL", env[0])
			t.Setenv("LLM_API_KEY", env[1])
			if _, err := config.Load(); err == nil || strings.Contains(err.Error(), "sk-secret") {
				t.Errorf("err = %v", err)
			}
		})
	}
	t.Setenv("LLM_BASE_URL", "https://ark.cn-beijing.volces.com/api/v3")
	t.Setenv("LLM_API_KEY", "sk-secret")
	cfg, err = config.Load()
	if err != nil || cfg.LLM.APIKey != "sk-secret" {
		t.Fatalf("%+v, %v", cfg.LLM, err)
	}
	r := cfg.Redacted()
	if r["llm_api_key"] != "***" || r["llm_base_url"] != "https://ark.cn-beijing.volces.com/api/v3" {
		t.Errorf("Redacted = %v", r)
	}
}

// 地址可以写在配置文件的 llm 段，密钥不能写进配置文件。
func TestLoad_LLMConfigFile(t *testing.T) {
	setRequiredEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("llm:\n  base_url: https://llm.example.com/v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_FILE", path)
	t.Setenv("LLM_API_KEY", "k")
	cfg, err := config.Load()
	if err != nil || cfg.LLM.BaseURL != "https://llm.example.com/v1" {
		t.Fatalf("%+v, %v", cfg.LLM, err)
	}
	if err := os.WriteFile(path, []byte("llm:\n  base_url: https://llm.example.com/v1\n  api_key: k\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(); err == nil {
		t.Error("密钥写进配置文件应当报错")
	}
}
