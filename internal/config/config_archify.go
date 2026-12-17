package config

import "time"

// archifyRenderConfig 独立 argus-archify 无状态渲染容器配置（#226 / #238）。
// 与 CLI 前置（ArchifyBin）互补：配置了 ARGUS_ARCHIFY_URL（如 http://archify:3100）
// 时，影响面与仓库地图的 ?format=render 委托独立容器渲染自包含交互 HTML，远端异常自动
// fail-open 回退至内置视图；为空时零开销禁用。
type archifyRenderConfig struct {
	ArchifyURL           string
	ArchifyRenderTimeout time.Duration
}
