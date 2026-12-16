package app

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"app.local/internal/config"
	"app.local/internal/platform/crypto"
	"app.local/internal/platform/httpclient"
	"app.local/internal/platform/llm"
	"app.local/internal/platform/process"
)

// pgxpool.NewWithConfig 只解析配置、不立即连接，所以这些测试不需要真实 Postgres。

func discardLogger() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

func baseTestConfig() *config.Config {
	return &config.Config{
		DB: config.DBConfig{DSN: "postgres://app:app@127.0.0.1:5432/app?sslmode=disable"},
		Argon2: config.Argon2Params{
			MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32,
		},
		HTTP: config.HTTPConfig{
			BodyLimitBytes:           2 * 1024 * 1024,
			RequestTimeout:           5 * time.Second,
			GlobalRateLimitPerSecond: 1000,
			PublicBaseURL:            "https://api.example.com",
		},
		CORS: config.CORSConfig{AllowOrigins: []string{"https://example.com"}},
	}
}

func testModuleConfigs(t *testing.T) moduleConfigs {
	t.Helper()
	configs, err := loadModuleConfigs(config.NewSource())
	if err != nil {
		t.Fatal(err)
	}
	return configs
}

func TestNewInfra_WithoutRedis(t *testing.T) {
	in, err := NewInfra(t.Context(), baseTestConfig(), process.New("api", "test"), discardLogger())
	if err != nil {
		t.Fatalf("NewInfra() error = %v", err)
	}
	defer in.Close(t.Context())

	if in.Redis != nil {
		t.Error("没有配置 REDIS_ADDR 时不应该构造 Redis 客户端")
	}
	if len(in.Pingers) != 1 {
		t.Errorf("len(Pingers) = %d, want 1（只有数据库）", len(in.Pingers))
	}
	// 出站指标只有一份，注册在进程的 Registry 上：再注册一次必然冲突。
	if in.HTTPClientMetrics == nil {
		t.Fatal("出站指标没有构造")
	}
	if _, err := httpclient.NewMetrics(in.Metrics); err == nil {
		t.Error("出站指标应当已经注册进进程的 Registry")
	}
}

// 没配 LLM_BASE_URL 时不构造大模型客户端，但 token 用量指标照样注册（指标名在所有部署里稳定）；配了时构造。
func TestNewInfra_LLM(t *testing.T) {
	in, err := NewInfra(t.Context(), baseTestConfig(), process.New("worker", "test"), discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close(t.Context())
	if in.LLM != nil {
		t.Error("没有配置 LLM_BASE_URL 时不应构造客户端")
	}
	if _, err := llm.NewMetrics(in.Metrics); err == nil {
		t.Error("token 用量指标应当已经注册进进程的 Registry")
	}

	cfg := baseTestConfig()
	cfg.LLM = config.LLMConfig{BaseURL: "https://llm.example.com/v1", APIKey: "k"}
	configured, err := NewInfra(t.Context(), cfg, process.New("worker", "test"), discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer configured.Close(t.Context())
	if configured.LLM == nil {
		t.Error("配置了 LLM_BASE_URL 时应构造客户端")
	}
}

func TestNewInfra_WithRedis_RegistersPinger(t *testing.T) {
	mr := miniredis.RunT(t)
	cfg := baseTestConfig()
	cfg.Redis.Addr = mr.Addr()

	in, err := NewInfra(t.Context(), cfg, process.New("api", "test"), discardLogger())
	if err != nil {
		t.Fatalf("NewInfra() error = %v", err)
	}
	defer in.Close(t.Context())

	if in.Redis == nil {
		t.Fatal("配置了 REDIS_ADDR 就应该构造 Redis 客户端")
	}
	if len(in.Pingers) != 2 {
		t.Fatalf("len(Pingers) = %d, want 2（数据库 + Redis）", len(in.Pingers))
	}
	if err := in.Pingers[1].Ping(t.Context()); err != nil {
		t.Errorf("Redis Pinger 应该能 Ping 通 miniredis: %v", err)
	}
}

// 配了 GATEWAY_ASSERTION_PUBLIC_KEYS 时构造验证器，每个 kid 一条 gateway_assertion_key_info；没配时为 nil。
func TestNewInfra_AssertionVerifier(t *testing.T) {
	in, err := NewInfra(t.Context(), baseTestConfig(), process.New("api", "test"), discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	in.Close(t.Context())
	if in.AssertionVerifier != nil {
		t.Error("没配公钥时不应构造验证器")
	}

	_, pub, err := crypto.NewAssertionKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	cfg := baseTestConfig()
	cfg.Gateway.AssertionPublicKeys = map[string]string{"k2": pub, "k1": pub}
	in, err = NewInfra(t.Context(), cfg, process.New("api", "test"), discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close(t.Context())
	if in.AssertionVerifier == nil {
		t.Fatal("配了公钥时应构造验证器")
	}
	mfs, err := in.Metrics.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var kids []string
	for _, mf := range mfs {
		if mf.GetName() == "gateway_assertion_key_info" {
			for _, m := range mf.GetMetric() {
				kids = append(kids, m.GetLabel()[0].GetValue())
			}
		}
	}
	if len(kids) != 2 {
		t.Errorf("gateway_assertion_key_info kid = %v, want k1、k2", kids)
	}

	cfg.Gateway.AssertionPublicKeys = map[string]string{"k1": "AAAA"}
	if _, err := NewInfra(t.Context(), cfg, process.New("api", "test"), discardLogger()); err == nil ||
		!strings.Contains(err.Error(), "GATEWAY_ASSERTION_PUBLIC_KEYS") {
		t.Errorf("公钥不合法时 err = %v", err)
	}
}
