// Package channel 是 billing 的支付渠道适配层：每个渠道一个文件，把 internal/platform/payment/<渠道> 的外部协议适配成
// domain 定义的能力接口（Checkout 等）。Defs 是已实现渠道的唯一清单，配置校验和运行时的渠道注册表都从它推导。
package channel

import (
	"context"
	"fmt"

	"app.local/internal/config"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/httpclient"
)

// Def 是一个已实现的渠道。
type Def interface {
	// Name 是渠道编码，写进上架项和订单。
	Name() string
	// Load 读渠道自己的配置（环境变量按外部系统命名，如 WECHATPAY_*）并校验。凭证没配时返回 Enabled=false：渠道仍然登记
	// （后台可以配置它的上架项），只是不出现在商品列表、不能下单；只配了一半或格式不对返回错误，拒绝启动。
	Load(src *config.Source) (Settings, error)
	// Scenes 是渠道支持的全部支付场景（下单请求的 payment_scene），没有场景之分的渠道为空。
	Scenes() []string
	// Currencies 是我方定价时这个渠道能收的币种（ISO 4217，大写）；渠道定价的商店渠道为空。启用的渠道必须能收项目的币种
	// （BILLING_CURRENCY），由 billing.LoadConfig 检查。
	Currencies() []string
	// EnvVars 是渠道读的全部环境变量名：部署文件（如 deploy/docker-compose.yml）要把它们都传给 api 和 worker。
	EnvVars() []string
}

// Settings 是读完配置的渠道。配置在启动时读（LoadConfig），渠道在 billing.New 里用运行期依赖构造。
type Settings struct {
	Enabled bool
	// Redacted 是启动日志里这个渠道的配置快照，密钥已脱敏。
	Redacted map[string]any
	// New 构造渠道；没启用的渠道也要能构造（只登记，不调用外部接口）。
	New func(Deps) domain.Channel
}

// Deps 是渠道的运行期依赖，由 billing.New 从 billing.Deps 转交。
type Deps struct {
	// WeChatOpenIDs 查用户在某个微信应用下的 openid（微信 JSAPI 支付用），由组合根用 user 模块适配。
	WeChatOpenIDs WeChatOpenIDs
	// WeChatMini 是小程序的服务端能力（小程序虚拟支付用），由组合根用小程序登录的配置构造；没配小程序时为 nil。
	WeChatMini WeChatMini
	// HTTPClientMetrics 是出站调用的指标，进程里一份，由组合根构造；为 nil 时不记。
	HTTPClientMetrics *httpclient.Metrics
}

// WeChatOpenIDs 查用户在 appid 这个微信应用下的 openid；用户没有用这个应用登录过时返回空串，不报错。
type WeChatOpenIDs interface {
	WeChatOpenID(ctx context.Context, userID, appid string) (string, error)
}

// Defs 是已实现渠道的唯一清单，接入一个渠道就在这里加一项。
var Defs = []Def{WeChatPay{}, Alipay{}, Apple{}, WeChatXPay{}}

// Names 是已实现渠道的编码。
func Names() []string {
	names := make([]string, len(Defs))
	for i, d := range Defs {
		names[i] = d.Name()
	}
	return names
}

// Load 读全部已实现渠道的配置，顺序与 Defs 相同。
func Load(src *config.Source) ([]Settings, error) {
	out := make([]Settings, 0, len(Defs))
	for _, d := range Defs {
		s, err := d.Load(src)
		if err != nil {
			return nil, fmt.Errorf("channel %s: %w", d.Name(), err)
		}
		out = append(out, s)
	}
	return out, nil
}

// Registry 构造全部渠道交给 domain：全部登记，配了凭证的启用。
func Registry(settings []Settings, deps Deps) domain.Channels {
	all := make([]domain.Channel, 0, len(settings))
	var enabled []string
	for _, s := range settings {
		ch := s.New(deps)
		all = append(all, ch)
		if s.Enabled {
			enabled = append(enabled, ch.Name())
		}
	}
	return domain.NewChannels(all, enabled)
}
