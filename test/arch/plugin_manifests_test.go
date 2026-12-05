// plugin_manifests_test.go —— 部署形态插件清单的跨文件一致性守卫。
//
// 2026-12-04 实证：大 diff 下 correctness/security 120s 必斩（PR#580 实测），
// 569ae1f 只改了 docker-compose，镜像默认（plugins.example.yaml）、deploy/k8s
// 与 deploy/k8s20 内嵌 ConfigMap 仍是 120s——同一旋钮四处副本无门禁即漂移。
// 这里钉住「重审类插件的超时不得低于 600s」：副本可以增删字段，但超时不许
// 回退；新增部署形态时把路径加进 pluginManifestCases。
package arch

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// pluginManifestCases 部署形态清单（embedded=true 表示 plugins.yaml 内嵌在
// ConfigMap 的 data 字段里）。
var pluginManifestCases = []struct {
	path     string
	embedded bool
}{
	{"plugins.example.yaml", false},
	{"deploy/k8s/05-plugins-configmap.yaml", true},
	{"deploy/k8s20/70-plugins-cm.yaml", true},
}

func TestPluginManifestTimeouts(t *testing.T) {
	const minTimeout = 10 * time.Minute // 大 diff 实测：120s 必斩，600s 起步
	type agent struct {
		Name    string `yaml:"name"`
		Timeout string `yaml:"timeout"`
	}
	for _, c := range pluginManifestCases {
		var plugins struct {
			Agents []agent `yaml:"agents"`
		}
		raw, err := os.ReadFile(filepath.Join("..", "..", c.path))
		if err != nil {
			t.Fatalf("读取 %s: %v", c.path, err)
		}
		data := raw
		if c.embedded {
			var cm struct {
				Data map[string]string `yaml:"data"`
			}
			if err := yaml.Unmarshal(raw, &cm); err != nil {
				t.Fatalf("解析 %s ConfigMap: %v", c.path, err)
			}
			data = []byte(cm.Data["plugins.yaml"])
			if len(data) == 0 {
				t.Fatalf("%s 缺 data.plugins.yaml", c.path)
			}
		}
		if err := yaml.Unmarshal(data, &plugins); err != nil {
			t.Fatalf("解析 %s plugins.yaml: %v", c.path, err)
		}
		seen := map[string]bool{}
		for _, a := range plugins.Agents {
			if a.Name != "correctness" && a.Name != "security" {
				continue
			}
			seen[a.Name] = true
			d, err := time.ParseDuration(a.Timeout)
			if err != nil {
				t.Errorf("%s 插件 %s timeout=%q 不可解析: %v", c.path, a.Name, a.Timeout, err)
				continue
			}
			if d < minTimeout {
				t.Errorf("%s 插件 %s timeout=%s < %s：大 diff 会被硬斩（569ae1f 教训）", c.path, a.Name, d, minTimeout)
			}
		}
		for _, want := range []string{"correctness", "security"} {
			if !seen[want] {
				t.Errorf("%s 缺插件 %s（部署形态清单须与 plugins.example.yaml 同构）", c.path, want)
			}
		}
	}
}
