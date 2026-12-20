// Package config 承载 Argus 全部运行配置（design §6/§12）。
// 配置来源：环境变量（主，12-factor 部署面）+ ARGUS_CONFIG_FILE 可选 YAML
// 文件层（env 优先，core/config 严格模式未知键 fail-fast）；plugins.yaml
// 只声明插件清单，不承载服务配置。
package config

import "os"

// SupportedPlatforms 支持的 git 平台词表（单一事实源）：env 装载（ARGUS_<大写平台>_*）、
// 启动校验提示、webhook 事件词表完备性、MCP 工具描述口径、部署文档全部以此为准。
// 与上游 go-git-platform 注册后端集合的对齐由 config 防漂移测试把关（SDK 增删平台
// 即门禁红，强迫人工决策）；新增平台须同步 webhook_ensure 事件词表、mcpserver
// platformVocab 与 skills/argus-mcp/references/tools.md。
// gitcode：已实测接入（2026-12，iam-server#580 全链：审计/回帖/影响面/OCR）；
// 腾讯工蜂（tencent_code）：SDK 后端已注册，Argus 端未实测（文档已标注）。
var SupportedPlatforms = []string{"gitea", "forgejo", "github", "gitlab", "gitee", "gitcode", "tencent_code"}

func Load() *Config {
	cfg := loadCoreConfig()
	applyModelOpsConfig(cfg)
	applyLLMEmbeddingConfig(cfg)
	applyPlatformCredentials(cfg)
	// v9.7.0：env 装配快照（平台账户覆盖的继承基线与删除回退面）。必须在
	// LoadFileOverlay/LoadPlatformAccounts 之前固化，避免 YAML 文件层污染 env 基线。
	snapshotEnvPlatforms(cfg)
	// 配置文件层（oekit core/config 红利，ARGUS_CONFIG_FILE 可选）：env 装配
	// 完成后叠加——文件显式值优先于 env（core LoadBootstrap 默认语义），未显式
	// 配置项沿用 env 装配值；严格模式未知键 fail-fast（拼写错误不再静默）。
	// 文件缺失=降级 nil（env 行为不变）。
	if err := LoadFileOverlay(cfg); err != nil {
		panic("argus: 配置文件校验失败（" + os.Getenv("ARGUS_CONFIG_FILE") + "）: " + err.Error())
	}
	return cfg
}
