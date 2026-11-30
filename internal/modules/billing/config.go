package billing

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"app.local/internal/config"
	"app.local/internal/modules/billing/channel"
)

// Config 是 billing 的配置。渠道凭证按外部系统命名（WECHATPAY_* 等），随渠道一起接入。
type Config struct {
	// Timezone 是日历计算的时区：额度周期的锚点、月份按它算。
	Timezone string `yaml:"timezone"`
	// OrderTTL 是 pending 订单的有效期。
	OrderTTL time.Duration `yaml:"order_ttl"`
	// DefaultChannels 是客户端没有声明支付渠道时各平台的默认渠道，"平台:渠道|渠道"；没列出的平台用全部已启用的渠道。
	DefaultChannels map[string]string `yaml:"default_channels"`
	// RedeemPlatforms 是能用兑换码的端。Apple 不允许 App 内用自己的码解锁功能，默认只有 web。
	RedeemPlatforms []string `yaml:"redeem_platforms"`
	// channels 是各渠道读到的配置（channel.Defs 推导），由 LoadConfig 填入，渠道在 New 里构造。
	channels []channel.Settings
}

func DefaultConfig() Config {
	return Config{Timezone: "Asia/Shanghai", OrderTTL: 30 * time.Minute, RedeemPlatforms: []string{"web"}}
}

// LoadConfig 读 billing 段和 BILLING_* 环境变量。
func LoadConfig(src *config.Source) (Config, error) {
	cfg := DefaultConfig()
	if err := src.Section("billing", &cfg); err != nil {
		return Config{}, fmt.Errorf("billing config: %w", err)
	}
	for name, out := range map[string]any{
		"BILLING_TIMEZONE":         &cfg.Timezone,
		"BILLING_ORDER_TTL":        &cfg.OrderTTL,
		"BILLING_DEFAULT_CHANNELS": &cfg.DefaultChannels,
		"BILLING_REDEEM_PLATFORMS": &cfg.RedeemPlatforms,
	} {
		if err := src.Env(name, out); err != nil {
			return Config{}, fmt.Errorf("billing config: %w", err)
		}
	}
	if _, err := time.LoadLocation(cfg.Timezone); err != nil {
		return Config{}, fmt.Errorf("billing config: BILLING_TIMEZONE %q: %w", cfg.Timezone, err)
	}
	// 下限留出渠道预下单的最短要求（微信支付要求支付截止时间至少在下单 1 分钟之后）和用户付款的时间。
	if cfg.OrderTTL < 5*time.Minute || cfg.OrderTTL > 24*time.Hour {
		return Config{}, fmt.Errorf("billing config: BILLING_ORDER_TTL must be between 5m and 24h, got %s", cfg.OrderTTL)
	}
	for platform, list := range cfg.DefaultChannels {
		for _, ch := range channelList(list) {
			if !slices.Contains(channel.Names(), ch) {
				return Config{}, fmt.Errorf("billing config: BILLING_DEFAULT_CHANNELS: platform %s lists unknown channel %q (implemented: %v)", platform, ch, channel.Names())
			}
		}
	}
	loaded, err := channel.Load(src)
	if err != nil {
		return Config{}, fmt.Errorf("billing config: %w", err)
	}
	cfg.channels = loaded
	return cfg, nil
}

func channelList(s string) []string {
	var out []string
	for c := range strings.SplitSeq(s, "|") {
		if c = strings.TrimSpace(c); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func (c Config) defaultChannels() map[string][]string {
	out := map[string][]string{}
	for platform, list := range c.DefaultChannels {
		out[platform] = channelList(list)
	}
	return out
}

// Redacted 是启动日志里的配置快照：billing 自己的配置没有敏感项，渠道的由各渠道脱敏。
func (c Config) Redacted() map[string]any {
	out := map[string]any{
		"billing_timezone":         c.Timezone,
		"billing_order_ttl":        c.OrderTTL.String(),
		"billing_default_channels": c.DefaultChannels,
		"billing_redeem_platforms": c.RedeemPlatforms,
	}
	for _, l := range c.channels {
		for k, v := range l.Redacted {
			out[k] = v
		}
	}
	return out
}
