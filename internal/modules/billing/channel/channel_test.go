package channel

import (
	"context"
	"errors"
	"testing"

	"app.local/internal/config"
	"app.local/internal/modules/billing/domain"
)

type stubChannel struct{ name string }

func (c stubChannel) Name() string  { return c.name }
func (c stubChannel) Title() string { return c.name }

func (c stubChannel) CreatePayment(context.Context, domain.PaymentRequest) (map[string]any, error) {
	return nil, nil
}

type stubDef struct {
	name    string
	enabled bool
	err     error
}

func (d stubDef) Name() string { return d.name }

func (stubDef) EnvVars() []string { return nil }

func (stubDef) Scenes() []string { return nil }

func (stubDef) Currencies() []string { return nil }

func (d stubDef) Load(*config.Source) (Settings, error) {
	return Settings{
		Enabled: d.enabled, Redacted: map[string]any{d.name + "_enabled": d.enabled},
		New: func(Deps) domain.Channel { return stubChannel{d.name} },
	}, d.err
}

// 渠道清单是唯一来源：名字、配置读取、运行时的注册表都从 Defs 推导。
func TestDefs_DriveNamesLoadAndRegistry(t *testing.T) {
	saved := Defs
	t.Cleanup(func() { Defs = saved })
	Defs = []Def{stubDef{name: "a", enabled: true}, stubDef{name: "b"}}

	if got := Names(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("Names() = %v", got)
	}
	loaded, err := Load(config.NewSource())
	if err != nil {
		t.Fatal(err)
	}
	Registry(loaded, Deps{}) // 启用了没登记的渠道时 NewChannels panic
	if !loaded[0].Enabled || loaded[1].Enabled {
		t.Fatalf("配了凭证的启用，没配的只登记：%+v", loaded)
	}

	boom := errors.New("WECHATPAY_MCH_ID 配了一半")
	Defs = []Def{stubDef{name: "a", err: boom}}
	if _, err := Load(config.NewSource()); !errors.Is(err, boom) {
		t.Fatalf("渠道的配置错误拒绝启动：%v", err)
	}
}
