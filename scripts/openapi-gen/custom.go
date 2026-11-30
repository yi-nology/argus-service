// custom.go —— 手挂路由的 OpenAPI 补录（registerCustom 五端点 + G5 learnings
// 三端点）。与 main.go 的 paths 段衔接：同路径多方法共享路径块。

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
		{"get", "/metrics", "hertzmetrics.MetricsHandlerFor", "Prometheus 指标（ARGUS_METRICS_AUTH=1 时挂 Bearer）", true, "text"},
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
			e.line("responses:")
			e.push()
			e.line("'200':")
			e.push()
			e.line("description: %s", q("Prometheus 文本指标（非信封）"))
			e.line("content:")
			e.push()
			e.line("text/plain:")
			e.push()
			e.line("schema:")
			e.push()
			e.line("type: string")
			e.pop()
			e.pop()
			e.pop()
			e.pop()
			e.pop()
		case "jsonrpc":
			e.line("responses:")
			e.push()
			e.line("'200':")
			e.push()
			e.line("description: %s", q("JSON-RPC 2.0 响应体（WithSkipPaths 豁免信封）"))
			e.line("content:")
			e.push()
			e.line("application/json:")
			e.push()
			e.line("schema:")
			e.push()
			e.line("type: object")
			e.pop()
			e.pop()
			e.pop()
			e.pop()
			e.pop()
		case "learnings-list":
			e.line("parameters:")
			e.push()
			queryParam(e, "platform", "string", false, "仓库坐标段（可选过滤）")
			queryParam(e, "owner", "string", false, "仓库坐标段")
			queryParam(e, "repo", "string", false, "仓库坐标段")
			queryParam(e, "review_state", "string", false, "pending|approved|rejected，空=全部")
			queryParam(e, "limit", "integer", false, "缺省 50，上限 200")
			e.pop()
			e.line("responses:")
			e.push()
			e.line("'200':")
			e.push()
			e.line("description: %s", q("成功（信封 data=LearningsListData）"))
			e.line("content:")
			e.push()
			e.line("application/json:")
			e.push()
			renderEnvelopeData(e, "LearningsListData")
			e.pop()
			e.pop()
			e.pop()
			e.pop()
			e.line("default:")
			e.push()
			renderError(e)
			e.pop()
		case "learnings-detail":
			e.line("parameters:")
			e.push()
			keyParamItem(e)
			queryParam(e, "platform", "string", true, "仓库坐标（必填）")
			queryParam(e, "owner", "string", true, "仓库坐标（必填）")
			queryParam(e, "repo", "string", true, "仓库坐标（必填）")
			queryParam(e, "plugin", "string", false, "可选；pattern_key 含 plugin 分量，仓内同键理论唯一")
			e.pop()
			e.line("responses:")
			e.push()
			e.line("'200':")
			e.push()
			e.line("description: %s", q("成功（信封 data=LearningDetailData）"))
			e.line("content:")
			e.push()
			e.line("application/json:")
			e.push()
			renderEnvelopeData(e, "LearningDetailData")
			e.pop()
			e.pop()
			e.pop()
			e.pop()
			e.line("default:")
			e.push()
			renderError(e)
			e.pop()
		case "learnings-review":
			e.line("parameters:")
			e.push()
			keyParamItem(e)
			queryParam(e, "platform", "string", true, "仓库坐标（必填）")
			queryParam(e, "owner", "string", true, "仓库坐标（必填）")
			queryParam(e, "repo", "string", true, "仓库坐标（必填）")
			queryParam(e, "plugin", "string", false, "可选")
			e.pop()
			e.line("requestBody:")
			e.push()
			e.line("required: true")
			e.line("content:")
			e.push()
			e.line("application/json:")
			e.push()
			e.line("schema:")
			e.push()
			e.line("$ref: %s", q("#/components/schemas/LearningReviewRequest"))
			e.pop()
			e.pop()
			e.pop()
			e.pop()
			e.line("responses:")
			e.push()
			e.line("'200':")
			e.push()
			e.line("description: %s", q("成功（信封 data=LearningReviewData，写回后最新条目）"))
			e.line("content:")
			e.push()
			e.line("application/json:")
			e.push()
			renderEnvelopeData(e, "LearningReviewData")
			e.pop()
			e.pop()
			e.pop()
			e.pop()
			e.line("default:")
			e.push()
			renderError(e)
			e.pop()
		case "telemetry":
			e.line("requestBody:")
			e.push()
			e.line("required: true")
			e.line("content:")
			e.push()
			e.line("application/json:")
			e.push()
			e.line("schema:")
			e.push()
			e.line("$ref: %s", q("#/components/schemas/ClientTelemetryRequest"))
			e.pop()
			e.pop()
			e.pop()
			e.pop()
			e.line("responses:")
			e.push()
			e.line("'200':")
			e.push()
			e.line("description: %s", q("已收（信封 data=null；样本只进日志与计数，不回显）"))
			e.line("content:")
			e.push()
			e.line("application/json:")
			e.push()
			renderEnvelopeData(e, "")
			e.pop()
			e.pop()
			e.pop()
			e.pop()
			e.line("default:")
			e.push()
			renderError(e)
			e.pop()
		case "platforms-list":
			e.line("responses:")
			e.push()
			e.line("'200':")
			e.push()
			e.line("description: %s", q("成功（信封 data=PlatformAccountsData）"))
			e.line("content:")
			e.push()
			e.line("application/json:")
			e.push()
			renderEnvelopeData(e, "PlatformAccountsData")
			e.pop()
			e.pop()
			e.pop()
			e.pop()
			e.line("default:")
			e.push()
			renderError(e)
			e.pop()
		case "platforms-write":
			e.line("requestBody:")
			e.push()
			e.line("required: true")
			e.line("content:")
			e.push()
			e.line("application/json:")
			e.push()
			e.line("schema:")
			e.push()
			e.line("$ref: %s", q("#/components/schemas/PlatformAccountInput"))
			e.pop()
			e.pop()
			e.pop()
			e.pop()
			e.line("responses:")
			e.push()
			e.line("'200':")
			e.push()
			e.line("description: %s", q("成功（信封 data=PlatformAccountData）"))
			e.line("content:")
			e.push()
			e.line("application/json:")
			e.push()
			renderEnvelopeData(e, "PlatformAccountData")
			e.pop()
			e.pop()
			e.pop()
			e.pop()
			e.line("default:")
			e.push()
			renderError(e)
			e.pop()
		case "platforms-delete":
			e.line("responses:")
			e.push()
			e.line("'200':")
			e.push()
			e.line("description: %s", q("成功（信封 data.deleted）"))
			e.line("content:")
			e.push()
			e.line("application/json:")
			e.push()
			renderEnvelopeData(e, "")
			e.pop()
			e.pop()
			e.pop()
			e.pop()
			e.line("default:")
			e.push()
			renderError(e)
			e.pop()
		case "platforms-test":
			e.line("responses:")
			e.push()
			e.line("'200':")
			e.push()
			e.line("description: %s", q("测试结果（信封 data=PlatformAccountTestData）"))
			e.line("content:")
			e.push()
			e.line("application/json:")
			e.push()
			renderEnvelopeData(e, "PlatformAccountTestData")
			e.pop()
			e.pop()
			e.pop()
			e.pop()
			e.line("default:")
			e.push()
			renderError(e)
			e.pop()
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

// keyParamItem key 路径参数列表项（parameters 块由调用方开合）。

func keyParamItem(e *emitter) {
	e.line("- name: key")
	e.push()
	e.line("in: path")
	e.line("required: true")
	e.line("schema:")
	e.push()
	e.line("type: string")
	e.line("description: %s", q("pattern_key（sha256(plugin\\x00normalize(comment)) 前 16 hex）"))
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
