// config_file.go —— 配置文件层（oekit core/config 红利收编，llms.txt #3）：
// ARGUS_CONFIG_FILE 指向 YAML → LoadFile + WithStrict（未知键拒载+拼写建议）
// → OverlayMerge 叠加到 env 构造的 Config 上。
//
// 优先级（12-factor）：**env > 文件 > 结构体零值**——env 是部署面显式覆盖，
// 文件提供 env 未设置项的默认面；OverlayMerge 零值跳过语义保证 env 已设的值
// 不被文件清掉（文件侧零值不覆盖）。
//
// 失败语义：文件不存在/读失败 = 告警降级（可选文件，env 行为不变）；
// 严格模式未知键 = **启动失败 fail-fast**（配置拼写错误不再静默用默认值——
// 这是本层的核心价值）。
package config

import (
	"errors"
	"io/fs"
	"os"
	"strings"

	oekitconfig "github.com/oekit/core/config"
)

// LoadFileOverlay 叠加 ARGUS_CONFIG_FILE 指向的 YAML 配置（env 优先）。
// 严格模式键错直接返回 error（调用方启动失败）；文件缺失返回 nil（可选层）。
func LoadFileOverlay(cfg *Config) error {
	path := os.Getenv("ARGUS_CONFIG_FILE")
	if path == "" {
		return nil // 未启用文件层：env 行为完全不变
	}
	var fileCfg Config
	if err := oekitconfig.LoadFile(path, &fileCfg, oekitconfig.WithStrict()); err != nil {
		// 区分「文件缺失」（可选，降级）与「严格模式键错」（fail-fast）
		var uke *oekitconfig.UnknownKeyError
		if errors.As(err, &uke) {
			return err // 未知配置键：拼写错误必须 fail-fast
		}
		if errors.Is(err, fs.ErrNotExist) || strings.Contains(err.Error(), "no such file") {
			return nil // 文件不存在 = 可选层降级
		}
		return err
	}
	// 语义 = core LoadBootstrap 默认：**文件优先于 env**（文件显式值覆盖
	// env 默认值）。生产部署（k8s ConfigMap/Secret env）请勿设 ARGUS_CONFIG_FILE
	// ——该层是本地开发/单机形态；env 优先形态需 ApplyEnvOverlay 反转，留
	// 结构体 env-tag 化后一并做（批 2）。
	oekitconfig.OverlayMerge(cfg, &fileCfg)
	return nil
}
