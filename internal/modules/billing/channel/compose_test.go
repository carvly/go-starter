package channel

import (
	"os"
	"testing"

	"go.yaml.in/yaml/v4"
)

// deploy/docker-compose.yml 只把显式列出的变量传进容器：每个已实现渠道读的变量都要传给 api（收通知、下单）和 worker
// （查单、关单、退款、确认发货），否则按 .env.example 配齐后渠道在容器里仍是未启用。
func TestComposePassesChannelEnv(t *testing.T) {
	data, err := os.ReadFile("../../../../deploy/docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	var compose struct {
		Services map[string]struct {
			Environment map[string]any `yaml:"environment"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &compose); err != nil {
		t.Fatal(err)
	}
	for _, svc := range []string{"api", "worker"} {
		env := compose.Services[svc].Environment
		for _, d := range Defs {
			for _, name := range d.EnvVars() {
				if _, ok := env[name]; !ok {
					t.Errorf("%s 没有传渠道 %s 的 %s", svc, d.Name(), name)
				}
			}
		}
	}
}
