package user

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"app.local/internal/config"
	"app.local/internal/platform/crypto"
)

func setAuthEnv(t *testing.T) {
	t.Helper()
	t.Setenv("WECHAT_WEB_APP_ID", "web-appid")
	t.Setenv("WECHAT_WEB_SECRET", "web-secret")
	t.Setenv("WECHAT_MP_APP_ID", "mp-appid")
	t.Setenv("WECHAT_MP_SECRET", "mp-secret")
	t.Setenv("WECHAT_MINI_APP_ID", "mini-appid")
	t.Setenv("WECHAT_MINI_SECRET", "mini-secret")
	t.Setenv("WECHAT_APP_APP_ID", "app-appid")
	t.Setenv("WECHAT_APP_SECRET", "app-secret")
}

func TestLoadConfig_RequiredAndDefaults(t *testing.T) {
	setAuthEnv(t)
	cfg, err := LoadConfig(config.NewSource())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SessionMaxAge != DefaultConfig().SessionMaxAge || cfg.SessionIdleTimeout != DefaultConfig().SessionIdleTimeout {
		t.Errorf("session defaults = %+v", cfg)
	}
	if !cfg.WeChat.Web.Enabled() || !cfg.WeChat.MP.Enabled() || !cfg.WeChat.Mini.Enabled() || !cfg.WeChat.App.Enabled() {
		t.Errorf("微信入口没有全部启用：%+v", cfg.WeChat)
	}
}

func TestLoadConfig_WeChatEntriesOptionalButMustBeComplete(t *testing.T) {
	setAuthEnv(t)
	for _, key := range []string{"WECHAT_WEB_APP_ID", "WECHAT_WEB_SECRET", "WECHAT_MP_APP_ID", "WECHAT_MP_SECRET", "WECHAT_APP_APP_ID", "WECHAT_APP_SECRET"} {
		t.Setenv(key, "")
	}
	cfg, err := LoadConfig(config.NewSource())
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.WeChat.Mini.Enabled() || cfg.WeChat.Web.Enabled() || cfg.WeChat.MP.Enabled() || cfg.WeChat.App.Enabled() {
		t.Errorf("enabled entries = %+v", cfg.WeChat)
	}
	t.Setenv("WECHAT_MP_APP_ID", "mp-only")
	if _, err := LoadConfig(config.NewSource()); err == nil || !strings.Contains(err.Error(), "WECHAT_MP") {
		t.Fatalf("half-configured error = %v", err)
	}
}

func TestLoadConfig_RejectsInvalidSessionDurations(t *testing.T) {
	for _, name := range []string{"USER_SESSION_MAX_AGE", "USER_SESSION_IDLE_TIMEOUT", "USER_REAUTH_WINDOW"} {
		t.Run(name, func(t *testing.T) {
			setAuthEnv(t)
			t.Setenv(name, "0s")
			if _, err := LoadConfig(config.NewSource()); err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("%s=0 error = %v, want 写明 %s", name, err, name)
			}
		})
	}
}

func TestLoadConfig_SecretInYAMLRejected(t *testing.T) {
	setAuthEnv(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("user:\n  otp_hmac_key: leaked\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_FILE", path)
	t.Setenv("DB_DSN", "postgres://unused")
	t.Setenv("CORS_ALLOW_ORIGINS", "https://example.com")
	infra, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(infra.Source); err == nil {
		t.Fatal("secret in YAML should fail")
	}
}

func TestConfig_Redacted(t *testing.T) {
	cfg := Config{OTPHMACKey: "secret", AssertionSigningKey: "secret"}
	for _, key := range []string{"otp_hmac_key", "assertion_signing_key"} {
		if got := cfg.Redacted()[key]; got != "***" {
			t.Errorf("%s = %v", key, got)
		}
	}
}

func TestLoadConfig_SessionSlotLimit(t *testing.T) {
	setAuthEnv(t)
	cfg, err := LoadConfig(config.NewSource())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SessionSlotLimit != 0 || configuredSessionPolicy(cfg) != nil {
		t.Errorf("默认不启用会话策略：limit=%d", cfg.SessionSlotLimit)
	}
	t.Setenv("USER_SESSION_SLOT_LIMIT", "1")
	if cfg, err = LoadConfig(config.NewSource()); err != nil || configuredSessionPolicy(cfg) == nil {
		t.Errorf("USER_SESSION_SLOT_LIMIT=1 应启用内置策略：%v", err)
	}
	for _, bad := range []string{"-1", "one"} {
		t.Setenv("USER_SESSION_SLOT_LIMIT", bad)
		if _, err := LoadConfig(config.NewSource()); err == nil || !strings.Contains(err.Error(), "USER_SESSION_SLOT_LIMIT") {
			t.Errorf("USER_SESSION_SLOT_LIMIT=%q error = %v, want 指明配置项的错误", bad, err)
		}
	}
}

// 网关鉴权的启动校验：模式取值、gateway 模式要有公钥、签名私钥与 kid 成对、公钥清单里必须有签发方自己的公钥。
func TestLoadConfig_GatewayChecks(t *testing.T) {
	priv, pub, err := crypto.NewAssertionKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	_, otherPub, _ := crypto.NewAssertionKeyPair()
	ok := map[string]map[string]string{
		"默认 session":  {},
		"gateway 有公钥": {"USER_AUTH_MODE": "gateway", "GATEWAY_ASSERTION_PUBLIC_KEYS": "k1:" + pub},
		"签发方的公钥在清单里":  {"USER_ASSERTION_SIGNING_KEY": priv, "USER_ASSERTION_SIGNING_KID": "k1", "GATEWAY_ASSERTION_PUBLIC_KEYS": "k0:" + otherPub + ",k1:" + pub},
	}
	for name, env := range ok {
		t.Run(name, func(t *testing.T) {
			setAuthEnv(t)
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, err := LoadConfig(config.NewSource()); err != nil {
				t.Errorf("LoadConfig() error = %v", err)
			}
		})
	}
	bad := map[string]struct {
		env  map[string]string
		want string
	}{
		"模式取值不对":       {map[string]string{"USER_AUTH_MODE": "trusted"}, "USER_AUTH_MODE"},
		"gateway 没有公钥": {map[string]string{"USER_AUTH_MODE": "gateway"}, "GATEWAY_ASSERTION_PUBLIC_KEYS"},
		"私钥缺 kid":      {map[string]string{"USER_ASSERTION_SIGNING_KEY": priv, "GATEWAY_ASSERTION_PUBLIC_KEYS": "k1:" + pub}, "USER_ASSERTION_SIGNING_KID"},
		"私钥不合法":        {map[string]string{"USER_ASSERTION_SIGNING_KEY": "AAAA", "USER_ASSERTION_SIGNING_KID": "k1", "GATEWAY_ASSERTION_PUBLIC_KEYS": "k1:" + pub}, "USER_ASSERTION_SIGNING_KEY"},
		"清单为空":         {map[string]string{"USER_ASSERTION_SIGNING_KEY": priv, "USER_ASSERTION_SIGNING_KID": "k1"}, "GATEWAY_ASSERTION_PUBLIC_KEYS"},
		"清单里没有这个 kid":  {map[string]string{"USER_ASSERTION_SIGNING_KEY": priv, "USER_ASSERTION_SIGNING_KID": "k1", "GATEWAY_ASSERTION_PUBLIC_KEYS": "k0:" + pub}, "USER_ASSERTION_SIGNING_KID"},
		"kid 对但公钥不匹配":  {map[string]string{"USER_ASSERTION_SIGNING_KEY": priv, "USER_ASSERTION_SIGNING_KID": "k1", "GATEWAY_ASSERTION_PUBLIC_KEYS": "k1:" + otherPub}, "USER_ASSERTION_SIGNING_KID"},
	}
	for name, tc := range bad {
		t.Run(name, func(t *testing.T) {
			setAuthEnv(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if _, err := LoadConfig(config.NewSource()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("LoadConfig() error = %v, want 写明 %s", err, tc.want)
			}
		})
	}
}

func setAliyunSMSEnv(t *testing.T) {
	t.Helper()
	t.Setenv("ALIYUN_SMS_ACCESS_KEY_ID", "ak")
	t.Setenv("ALIYUN_SMS_ACCESS_KEY_SECRET", "aliyun-secret")
	t.Setenv("ALIYUN_SMS_SIGN_NAME", "示例")
	t.Setenv("ALIYUN_SMS_TEMPLATE_CODE", "SMS_1")
}

func TestLoadConfig_OTP(t *testing.T) {
	key := strings.Repeat("k", 32)
	t.Run("默认不启用", func(t *testing.T) {
		setAuthEnv(t)
		cfg, err := LoadConfig(config.NewSource())
		if err != nil || cfg.OTPEnabled() {
			t.Fatalf("OTPEnabled = %v, err = %v, want 默认不启用", cfg.OTPEnabled(), err)
		}
	})
	t.Run("密钥、预算和短信服务商都配齐才启用，密钥不进 Redacted", func(t *testing.T) {
		setAuthEnv(t)
		setAliyunSMSEnv(t)
		t.Setenv("USER_OTP_HMAC_KEY", key)
		t.Setenv("USER_SMS_DAILY_BUDGET", "5000")
		cfg, err := LoadConfig(config.NewSource())
		if err != nil || !cfg.OTPEnabled() || cfg.SMSDailyBudget != 5000 || !cfg.AliyunSMS.Enabled() {
			t.Fatalf("cfg = %+v, err = %v", cfg, err)
		}
		r := cfg.Redacted()
		if r["otp_hmac_key"] != "***" || r["sms_daily_budget"] != int64(5000) {
			t.Errorf("Redacted = %v", r)
		}
		for k, v := range r {
			if v == "aliyun-secret" || v == key {
				t.Errorf("Redacted 的 %s 泄露了密钥", k)
			}
		}
	})
	for name, env := range map[string]map[string]string{
		"只配密钥":     {"USER_OTP_HMAC_KEY": key},
		"只配预算":     {"USER_SMS_DAILY_BUDGET": "10"},
		"密钥太短":     {"USER_OTP_HMAC_KEY": "short", "USER_SMS_DAILY_BUDGET": "10"},
		"预算为负数":    {"USER_OTP_HMAC_KEY": key, "USER_SMS_DAILY_BUDGET": "-1"},
		"启用但没有服务商": {"USER_OTP_HMAC_KEY": key, "USER_SMS_DAILY_BUDGET": "10"},
		"阿里云只配一部分": {"USER_OTP_HMAC_KEY": key, "USER_SMS_DAILY_BUDGET": "10", "ALIYUN_SMS_ACCESS_KEY_ID": "ak"},
		"有服务商但没启用": {"ALIYUN_SMS_ACCESS_KEY_ID": "ak", "ALIYUN_SMS_ACCESS_KEY_SECRET": "s", "ALIYUN_SMS_SIGN_NAME": "x", "ALIYUN_SMS_TEMPLATE_CODE": "SMS_1"},
	} {
		t.Run(name, func(t *testing.T) {
			setAuthEnv(t)
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, err := LoadConfig(config.NewSource()); err == nil || !strings.Contains(err.Error(), "_") {
				t.Fatalf("error = %v, want 配置错误并写明变量名", err)
			}
		})
	}
}
