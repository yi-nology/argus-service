// custom.go —— 手挂路由的 OpenAPI 补录（registerCustom 五端点 + G5 learnings
// 三端点）。与 main.go 的 paths 段衔接：同路径多方法共享路径块。
//
// 已知覆盖面（不静默）：本表只收录对外契约的稳定子集（公共探针/MCP/learnings/
// telemetry/platforms/tenants）。SSO、审计、批次控制台、controlplane webhook
// 等手挂路由尚未收录——增补前先定 schema；当前完整路由面以
// docs/guide/API-COMPAT.md 为准（此处是生成器缺口，不是服务缺口）。

package main

import (
	"strings"
)

type customOp struct {
	method, path, summary, desc string
	public                      bool
	kind                        string // envelope | text | jsonrpc | learnings-*
}

// renderCustomPaths 手挂路由（registerCustom 五端点 + G5 learnings 三端点）。

func renderCustomPaths(e *emitter, emitted map[string]bool) {
	ops := []customOp{
		{"get", "/healthz", "health.PingHandler", "进程存活探针（零依赖；统一信封）", true, "envelope"},
		{"get", "/readyz", "health.NewHealthHandler", "就绪探针（DB/LLM/守卫检查，任一失败 503）", true, "envelope"},
		{"get", "/version", "versionh.Handler", "版本元数据（ldflags 注入值 + uptime）", true, "envelope"},
		{"get", "/metrics", "hertzmetrics.MetricsHandlerFor", "Prometheus 指标（ARGUS_METRICS_AUTH 默认开、要求 Bearer；=0 显式关闭时为公开端点）", false, "text"},
		{"get", "/mcp", "mcpserver.HertzBridge", "MCP streamable http（Bearer；JSON-RPC 2.0 裸协议体，无信封）", false, "jsonrpc"},
		{"post", "/mcp", "mcpserver.HertzBridge", "MCP streamable http（Bearer；JSON-RPC 2.0 裸协议体，无信封）", false, "jsonrpc"},
		{"delete", "/mcp", "mcpserver.HertzBridge", "MCP 会话终止（Bearer）", false, "jsonrpc"},
		{"get", "/learnings", "service.RegisterLearningsRoutes", "G5 学习环透明面清单：pattern_key/text/插件/计数/置信度/审阅字段；按仓库与 review_state 过滤（read_repository 档，行过滤）", false, "learnings-list"},
		{"get", "/learnings/{key}", "service.RegisterLearningsRoutes", "G5 单条明细 + 溯源样本（finding_prints 反查，best-effort）；query 必填 platform/owner/repo（pattern_key 不含仓库分量），plugin 可选", false, "learnings-detail"},
		{"post", "/learnings/{key}/review", "service.RegisterLearningsRoutes", "G5 审批写回：{state: approved|rejected, note?}（admin 裁定面 canDecide）；rejected 模式不再参与降噪，回滚=再裁一次", false, "learnings-review"},
		{"post", "/telemetry/client", "service.RegisterTelemetryRoutes", "D8 客户端错误遥测（免鉴权）：{kind: error|unhandledrejection|boundary|resource, message, stack?, url?}；只结构化留痕 + argus_client_errors_total 计数，载荷 16KB 上限、字段脱敏截断", true, "telemetry"},
		{"get", "/platforms", "service.RegisterPlatformsRoutes", "平台账户清单（admin canManage；掩码视图，凭据只出 has_* 布尔）", false, "platforms-list"},
		{"post", "/platforms", "service.RegisterPlatformsRoutes", "新建平台账户（admin canManage；token 必填，write-only 语义）；写后即热生效（免重启）", false, "platforms-write"},
		{"put", "/platforms/{key}", "service.RegisterPlatformsRoutes", "更新平台账户（admin canManage；凭据留空=保持原值）；写后即热生效", false, "platforms-write"},
		{"delete", "/platforms/{key}", "service.RegisterPlatformsRoutes", "删除平台账户（admin canManage）；env 同名平台下次重启恢复", false, "platforms-delete"},
		{"post", "/platforms/{key}/test", "service.RegisterPlatformsRoutes", "连接测试（admin canManage）：实测连通性 + 能力面（列仓/读写评审/webhook）", false, "platforms-test"},
		{"get", "/console/platform-repos", "service.RegisterPlatformsRoutes", "平台仓库发现（admin canManage）：平台账户凭据拉平台侧可访问仓库（≤200，投影白名单+排序）；token 仓库约束行过滤", false, "platform-repos-list"},
		{"post", "/console/platform-repos:register", "service.RegisterPlatformsRoutes", "批量登记 tenant_repos 路由表（admin canManage；登记即独占：同坐标换租户=覆盖）——「先选仓库」下拉随使用增长", false, "platform-repos-register"},
		// v9.7.0 租户平台准入矩阵（/settings/tenants）。
		{"get", "/console/tenants", "service.RegisterPlatformsRoutes", "租户清单（admin canManage）：矩阵行来源（DISTINCT tenant_id 聚合 + profile 标记）", false, "tenants-list"},
		{"get", "/console/tenant-platforms", "service.RegisterPlatformsRoutes", "租户平台准入矩阵（admin canManage）：平台 × 租户有效开关 + 基线快照", false, "tenant-platforms-matrix"},
		{"put", "/console/tenant-platforms/{tenant}/{platform}", "service.RegisterPlatformsRoutes", "写租户平台显式开关（admin canManage；body {enabled: bool}）", false, "tenant-platform-set"},
		{"delete", "/console/tenant-platforms/{tenant}/{platform}", "service.RegisterPlatformsRoutes", "删除租户平台显式开关，恢复基线/profile 默认（admin canManage）", false, "tenant-platform-reset"},
	}
	for _, op := range ops {
		if !emitted[op.path] {
			emitted[op.path] = true
			e.line("%s:", op.path)
			e.push()
		}
		e.line("%s:", op.method)
		e.push()
		e.line("summary: %s", q(op.summary))
		opID := op.method + "_" + strings.NewReplacer("/", "_", "{", "", "}", "").Replace(op.path)
		e.line("operationId: %s", q(opID))
		e.line("description: %s", q(op.desc))
		if op.public {
			e.line("security: []")
		}
		switch op.kind {
		case "text":
			renderCustomOpText(e, op)
		case "jsonrpc":
			renderCustomOpJsonrpc(e, op)
		case "learnings-list":
			renderCustomOpLearningsList(e, op)
		case "learnings-detail":
			renderCustomOpLearningsDetail(e, op)
		case "learnings-review":
			renderCustomOpLearningsReview(e, op)
		case "telemetry":
			renderCustomOpTelemetry(e, op)
		case "platforms-list":
			renderCustomOpPlatformsList(e, op)
		case "platforms-write":
			renderCustomOpPlatformsWrite(e, op)
		case "platforms-delete":
			renderCustomOpPlatformsDelete(e, op)
		case "platforms-test":
			renderCustomOpPlatformsTest(e, op)
		case "platform-repos-list":
			renderCustomOpPlatformReposList(e, op)
		case "platform-repos-register":
			renderCustomOpPlatformReposRegister(e, op)
		case "tenants-list":
			renderCustomOpTenantsList(e, op)
		case "tenant-platforms-matrix":
			renderCustomOpTenantPlatformMatrix(e, op)
		case "tenant-platform-set":
			renderCustomOpTenantPlatformSet(e, op)
		case "tenant-platform-reset":
			renderCustomOpTenantPlatformReset(e, op)
		}
		e.pop()
		if !customFollows(ops, op) {
			e.pop()
		}
	}
}

// customFollows 判同路径在 cur 之后是否还有手挂方法（push/pop 配对）。

func customFollows(ops []customOp, cur customOp) bool {
	idx := -1
	for i, o := range ops {
		if o.method == cur.method && o.path == cur.path {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	for _, o := range ops[idx+1:] {
		if o.path == cur.path {
			return true
		}
	}
	return false
}

// keyDescLearnings / keyDescPlatforms {key} 路径参数的语义描述（learnings=
// pattern_key 指纹；platforms=平台键词表）。
const (
	keyDescLearnings = "pattern_key（sha256(plugin\\x00normalize(comment)) 前 16 hex）"
	keyDescPlatforms = "平台键（SupportedPlatforms 词表：gitea/github/gitlab…）"
)

// keyParamItem key 路径参数列表项（parameters 块由调用方开合）。
func keyParamItem(e *emitter, desc string) {
	e.line("- name: key")
	e.push()
	e.line("in: path")
	e.line("required: true")
	e.line("schema:")
	e.push()
	e.line("type: string")
	e.line("description: %s", q(desc))
	e.pop()
	e.pop()
}

// renderTelemetrySchema D8 客户端遥测 body schema（与
// internal/service/service_telemetry_routes.go 的 JSON 标签逐字段对齐——
// 生成面手写副本，字段变更需同步两侧）。

func renderTelemetrySchema(e *emitter) {
	e.line("ClientTelemetryRequest:")
	e.push()
	e.line("type: object")
	e.line("description: %s", q("D8 客户端错误样本（window.error/unhandledrejection/ErrorBoundary）"))
	e.line("required: [kind, message]")
	e.line("properties:")
	e.push()
	e.line("kind:")
	e.push()
	e.line("type: string")
	e.line("enum: [error, unhandledrejection, boundary, resource, other]")
	e.pop()
	e.line("message:")
	e.push()
	e.line("type: string")
	e.line("description: %s", q("错误消息（服务端剥控制字符并截断 ≤2048 rune）"))
	e.pop()
	e.line("stack:")
	e.push()
	e.line("type: string")
	e.line("description: %s", q("可选调用栈（截断 ≤8192 rune）"))
	e.pop()
	e.line("url:")
	e.push()
	e.line("type: string")
	e.line("description: %s", q("出错页面 URL（截断 ≤512 rune）"))
	e.pop()
	e.pop()
	e.pop()
}
