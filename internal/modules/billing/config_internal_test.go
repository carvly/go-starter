package billing

import (
	"strings"
	"testing"

	"app.local/internal/config"
	"app.local/internal/modules/billing/channel"
)

// 币种只校验配置本身：格式对，每个启用的我方定价渠道能收这个币种；没启用的渠道和商店渠道（Apple 按地区定价）不参与。
func TestCheckCurrency(t *testing.T) {
	enabled := func(names ...string) []channel.Settings {
		out := make([]channel.Settings, len(channel.Defs))
		for i, d := range channel.Defs {
			for _, n := range names {
				out[i].Enabled = out[i].Enabled || d.Name() == n
			}
		}
		return out
	}
	for _, tc := range []struct {
		name, currency string
		enabled        []string
		wantErr        string
	}{
		{"默认人民币", "CNY", []string{channel.WeChatPayName, channel.AlipayName, channel.WeChatXPayName, channel.AppleName}, ""},
		{"没有启用的渠道", "USD", nil, ""},
		{"只启用 Apple", "USD", []string{channel.AppleName}, ""},
		{"启用的渠道不收", "USD", []string{channel.AlipayName}, "channel alipay is enabled and only accepts CNY"},
		{"小写", "cny", nil, "three-letter uppercase"},
		{"空", "", nil, "three-letter uppercase"},
	} {
		err := checkCurrency(tc.currency, channel.Defs, enabled(tc.enabled...))
		if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("%s：checkCurrency(%q) = %v，want %q", tc.name, tc.currency, err, tc.wantErr)
		}
	}
}

func TestLoadConfig_Currency(t *testing.T) {
	cfg, err := LoadConfig(config.NewSource())
	if err != nil || cfg.Currency != "CNY" {
		t.Fatalf("默认 CNY：%q %v", cfg.Currency, err)
	}
	t.Setenv("BILLING_CURRENCY", "usd")
	if _, err := LoadConfig(config.NewSource()); err == nil || !strings.Contains(err.Error(), "BILLING_CURRENCY") {
		t.Fatalf("不合法的币种拒绝启动：%v", err)
	}
	t.Setenv("BILLING_CURRENCY", "USD")
	if cfg, err := LoadConfig(config.NewSource()); err != nil || cfg.Currency != "USD" || cfg.Redacted()["billing_currency"] != "USD" {
		t.Fatalf("没有启用的我方定价渠道时可以用 USD：%q %v", cfg.Currency, err)
	}
}
