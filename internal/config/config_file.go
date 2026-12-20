// config_file.go —— 配置文件层（oekit core/config 红利收编，llms.txt #3）：
// ARGUS_CONFIG_FILE 指向 YAML → LoadFile + WithStrict（未知键拒载+拼写建议）
// → OverlayMergeExplicit 叠加到 env 构造的 Config 上。
//
// 优先级：**文件 > env > 默认值**——文件显式出现的键（含 false/0/""）覆盖
// env 装配值，文件未出现的键沿用 env 值（与 TestLoadFileOverlayFileWins 一致）。
// 生产部署（k8s ConfigMap/Secret env）不设 ARGUS_CONFIG_FILE 即可保持纯 env 形态。
//
// 失败语义：文件不存在/读失败 = 降级 nil（可选文件，env 行为不变）；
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

// LoadFileOverlay 叠加 ARGUS_CONFIG_FILE 指向的 YAML 配置（文件显式值覆盖 env）。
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
	// 保留 YAML 中显式声明的零值（如 false / 0 / ""），避免 OverlayMerge 静默丢弃显式关闭语义。
	raw, rerr := os.ReadFile(path)
	if rerr == nil {
		if explicit, ferr := oekitconfig.FieldSetFromYAML(&fileCfg, raw); ferr == nil {
			oekitconfig.OverlayMergeExplicit(cfg, &fileCfg, explicit)
			return nil
		}
	}
	oekitconfig.OverlayMerge(cfg, &fileCfg)
	return nil
}
