package config

import "time"

// archifyRenderConfig 独立 argus-archify 无状态渲染容器配置（#226 / #238）。
// 与 CLI 前置（ArchifyBin）互补：配置了 ARGUS_ARCHIFY_URL（如 http://archify:3100）
// 时，影响面与仓库地图的交互 HTML 默认委托独立容器渲染自包含交互 HTML；远端异常
// 自动 fail-open 回退至静态列表降级页；为空时零开销禁用（同样走静态降级页）。
type archifyRenderConfig struct {
	ArchifyURL           string
	ArchifyRenderTimeout time.Duration
}
