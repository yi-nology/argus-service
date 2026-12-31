// service_authorizer.go —— 统一 Authorizer（v6.7.0 P0-02，#3）。
//
// 鉴权两层此前拆散：scope 档位（BearerMiddleware 按 method+path 判）+ 仓库约束
// （TokenReposFromContext 散落消费）。后者仅在部分读面生效——reports/stats/
// repomap/repo-settings 四读面漏接，持任意 read 档 token 即可跨仓读取完整审查
// 报告（service_repo_guard.go:47 的设计意图「单 token 泄露半径压到其 pattern
// 内」在读面失效）。
//
// 本文件是仓库维度的单点判定：HTTP / MCP / SSE 三出口的全部数据面都经这里。
//   - HTTP/MCP：各 service 方法入口判定（同一方法两出口天然共用）；
//   - SSE：/events handler 对每条事件判定（AuthorizeEvent）。
//
// 授予形态（grant）：Bearer token（scope+仓库约束由 BearerMiddleware 写入 ctx）
// / share HMAC 令牌（单资源绑定，中间件放行即授权该资源）/ webhook 平台签名
// 面（受信路径，不入 Authorizer）。share 与 webhook 不进 Bearer ctx，判定按
// 「无仓库约束 = 该 grant 已在更早环节绑定资源」处理——share 令牌是单资源
// HMAC，webhook 有签名校验，泄露半径由各自机制承担。

package service

import (
	"context"
	"errors"

	"github.com/yi-nology/argus/internal/obs"
)

// Authorize 仓库维度单点判定（v6.7.0 P0-02）：token 仓库约束（pattern）+
// 全局 ARGUS_REPO_ALLOWLIST 双门（repoAllowedFor 语义并入，读面此前漏接的
// 判定全部经本入口）。返回 false = 调用方必须拒绝（HTTP 403 / MCP 拒绝态 /
// SSE 过滤丢弃）。
func (s *Service) Authorize(ctx context.Context, platform, owner, repo string) bool {
	return authorize(s, ctx, platform, owner, repo)
}

// AuthorizeTask task_id 维度读取判定：token 带仓库约束时，task_id 直读
// （get_report/stages/findings/suggestion/impact/reports-by-ref）只能触达约束内
// 仓库的任务。platform=local（无仓语义任务）按「持有 task_id ≈ 持有能力」放行
// （taskVisible 语义并入）。
func (s *Service) AuthorizeTask(ctx context.Context, platform, owner, repo string) bool {
	return authorizeTask(s, ctx, platform, owner, repo)
}

// AuthorizeEvent SSE 事件出口的行级判定（/events handler 逐事件调用）：
// token 仓库约束外的任务事件不可见——跨实例事件总线（Outbox）投递的行同样
// 经此过滤，事件源不影响可见性。
// AuthorizeEvent SSE 事件出口的行级判定（/events handler 逐事件调用；
// evTenant 事件携带的租户归属字段，#105）。
func (s *Service) AuthorizeEvent(ctx context.Context, platform, owner, repo, evTenant string) bool {
	return authorizeEvent(s, ctx, platform, owner, repo, evTenant)
}

// AuthorizeRowFilter 聚合观测面（stats/usage/repo-settings 清单）的行级过滤器：
// token 带仓库约束时约束外仓库的行不可见（此前全量透出=跨仓元数据泄露）；
// 无约束 token 全量。返回 nil = 不过滤（调用方免逐行判定开销）。
func (s *Service) AuthorizeRowFilter(ctx context.Context) func(platform, owner, repo string) bool {
	return authorizeRowFilter(s, ctx)
}

// authzDeniedMetric P2-05（#16）授权拒绝计数（route×scope 维度）：约束外访问
// 的可观测面——泄露尝试/误配 token 的信号。
func authzDeniedMetric(ctx context.Context, route string) {
	obs.IncrAuthzDenied(ctx, route, ScopeFromContext(ctx))
}

// ErrAuthzDenied Authorize 拒绝的统一哨兵：HTTP handler 以 errors.Is 映射 403
// （区别于上游故障的 502/500）。MCP 面直接透出文案。
var ErrAuthzDenied = errors.New("仓库不在 token 仓库约束范围内")

// ---------- 路由授权矩阵（防漂移单源） ----------

// 授权门词表：仓库维度判定要求。与 IDL 路由一一对应（TestRouteAuthzMatrixCoversIDL
// 钉住「IDL 每条非白名单路由都有矩阵行」），TestAuthzRepoDenialMatrix 按行为面
// 钉住「矩阵声明判定的端点跨仓必 403/过滤」。
const (
	AuthzGateRepo        = "repo"   // 仓库三元组判定：Authorize → 越权 403
	AuthzGateTask        = "task"   // task_id/ref 维度判定：AuthorizeTask → 越权 403
	AuthzGateRowFilter   = "rows"   // 聚合清单行过滤：AuthorizeRowFilter → 越权行剔除
	AuthzGateEventFilter = "events" // SSE 事件流逐事件过滤：AuthorizeEvent
	AuthzGateExempt      = "exempt" // 赦免（Note 说明理由）
)

// routeAuthzMatrix 路由 → 授权门矩阵（P0-02 防漂移单源）。scope 档位由
// requiredScope（service_auth.go）判，本矩阵只管仓库维度。赦免名单：
//   - GET /reports/health —— 服务端运行健康（无仓库数据维度）；
//   - GET /agents —— Agent 词表元数据（非仓库数据）；repoConfig 查询路径在
//     方法内 Authorize（#301）；
//   - /controlplane/* —— 控制面人工介入（全局面，无仓库维度；admin 档由
//     requiredScope 前缀收口）；
//   - review_diff / review_diff_async 同理（本地 diff 无仓语义，MCP 面）。
//
// RouteAuthzRow 路由授权矩阵行（AuthzMatrix 导出供门禁测试消费）。
type RouteAuthzRow struct{ Method, Path, Gate, Note string }

var routeAuthzMatrix = []RouteAuthzRow{
	{"GET", "/events", AuthzGateEventFilter, "SSE 事件按 token 仓库约束过滤（P0-02）"},
	{"GET", "/tasks", AuthzGateRowFilter, "清单行过滤 taskListable（v3.140.0 已接，入矩阵防回退）"},
	{"GET", "/tasks/:taskId", AuthzGateTask, "taskVisible（v3.140.0 已接）"},
	{"GET", "/tasks/:taskId/impact", AuthzGateTask, "taskVisible（service_impact 已接）"},
	{"GET", "/tasks/:taskId/stages", AuthzGateTask, "taskVisible（v8.6 阶段时间线，service_agents 已接）"},
	{"GET", "/tasks/:taskId/events", AuthzGateTask, "taskVisible（#348 V14-d 持久化执行事件补读）"},
	{"POST", "/tasks/:taskId/handoff", AuthzGateTask, "canDecide 档 + taskVisible 仓库维度（#346 V14-b 主动接管）"},
	{"POST", "/tasks", AuthzGateRepo, "repoAllowedFor（建任务写面已接）"},
	{"POST", "/findings/suppress", AuthzGateRepo, "仓库三元组判定（v6.7.0 补：HTTP 写面此前无仓库维度）"},
	{"POST", "/findings/restore", AuthzGateRepo, "仓库三元组判定（v6.7.0 补，同 suppress）"},
	{"GET", "/findings", AuthzGateRepo, "意见治理台按仓清单（v8.5.0，方法内 Authorize）"},
	{"GET", "/reports/health", AuthzGateExempt, "服务端运行健康，无仓库数据维度"},
	{"GET", "/reports/:ref", AuthzGateTask, "按 SHA 解析任务后 taskVisible（v6.7.0 补：跨仓报告读取缺口）"},
	{"GET", "/repos/map", AuthzGateRepo, "repoAllowedFor（v6.7.0 补：跨仓地图渲染缺口）"},
	{"GET", "/repos/branches", AuthzGateRepo, "分支清单（v8.8.0；方法内 Authorize）"},
	{"GET", "/repos/crs", AuthzGateRepo, "PR/MR 列表（v8.8.1；方法内 Authorize）"},
	{"GET", "/stats/overview", AuthzGateRowFilter, "聚合行过滤（v6.7.0 补：跨仓统计元数据缺口）"},
	{"GET", "/console", AuthzGateRowFilter, "质量控制台聚合 stats/usage（#27；行过滤在 StatsOverview/UsageMonthly 内）"},
	{"GET", "/console/options", AuthzGateRowFilter, "控制台选项聚合（v8.7.0）：词表全量透出 + repos 行过滤（租户谓词 + AuthorizeRowFilter）"},
	{"GET", "/usage/monthly", AuthzGateRowFilter, "聚合行过滤（v6.7.0 补：跨仓用量元数据缺口）"},
	{"GET", "/usage/cost", AuthzGateRowFilter, "成本与配额视图（#354）：仓库/Bot/步骤三账聚合行过滤（Token 仓约束同 /usage/monthly）"},
	{"GET", "/repo-settings", AuthzGateRowFilter, "清单行过滤（v6.7.0 补）"},
	{"GET", "/repo-settings/:platform/:owner/*repo", AuthzGateRepo, "仓库三元组判定（v6.7.0 补）"},
	{"PUT", "/repo-settings/:platform/:owner/*repo", AuthzGateRepo, "admin 档之上的仓库维度（约束内 admin 才可写）"},
	{"DELETE", "/repo-settings/:platform/:owner/*repo", AuthzGateRepo, "admin 档之上的仓库维度"},
	// —— #48 控制面人工介入：仓库维度在方法内判定（#60 两级语义：无约束
	// admin=system_admin 全局；admin@pattern=repo_admin 仅约束内可见/可操作，
	// 列表行过滤 + 单资源 403 + token 指纹审计）——
	{"GET", "/controlplane/side-effects", AuthzGateExempt, "控制面 admin；repo_admin 行过滤（#60）"},
	{"POST", "/controlplane/side-effects/resolve", AuthzGateExempt, "控制面 admin；资源归属判定 403（#60）"},
	{"GET", "/controlplane/leases", AuthzGateExempt, "控制面 admin；repo_admin 行过滤（#60）"},
	{"POST", "/controlplane/leases/release", AuthzGateExempt, "控制面 admin；资源归属判定 403（#60）"},
	{"POST", "/controlplane/tasks/cancel", AuthzGateExempt, "控制面 admin；AuthorizeTask 仓库维度（#60）"},
	{"POST", "/controlplane/tasks/dry-run", AuthzGateExempt, "控制面 admin；AuthorizeTask 仓库维度（#60；G6 评测模式置/清）"},
	{"GET", "/audit", AuthzGateExempt, "控制面 admin；审计只读查询（G11，无仓库数据维度）"},
	{"POST", "/controlplane/shares/revoke", AuthzGateExempt, "控制面 admin；share 撤销（#91）"},
	{"GET", "/agents", AuthzGateExempt, "Agent 词表元数据；repoConfig 查询路径方法内 Authorize（#301）"},
	{"POST", "/agents/set-enabled", AuthzGateExempt, "插件能力开关（v9.4.0 admin 档，方法内 ScopeFromContext 判定；实例级无仓库维度）"},
	// —— V12-a ReviewBot 注册面：租户级实体，无仓库坐标；写 admin / 读 read ——
	{"POST", "/bots", AuthzGateExempt, "创建 ReviewBot（admin 档；无仓库坐标）"},
	{"GET", "/bots", AuthzGateExempt, "ReviewBot 列表（read 档；租户谓词）"},
	{"GET", "/bots/:botId", AuthzGateExempt, "ReviewBot 详情（read 档）"},
	{"PUT", "/bots/:botId", AuthzGateExempt, "更新 ReviewBot（admin 档）"},
	{"DELETE", "/bots/:botId", AuthzGateExempt, "软删除 ReviewBot（admin 档）"},
	{"POST", "/bots/:botId/publish", AuthzGateExempt, "发布版本（admin 档）"},
	{"POST", "/bots/:botId/rollback", AuthzGateExempt, "回滚版本（admin 档）"},
	{"POST", "/bots/:botId/clone", AuthzGateExempt, "克隆 Bot（admin 档）"},
	{"GET", "/bots/:botId/export", AuthzGateExempt, "导出配置（含 instructions，admin 档）"},
	{"POST", "/bots/import", AuthzGateExempt, "导入配置（admin 档）"},
	{"GET", "/bots/:botId/versions", AuthzGateExempt, "版本历史（read 档）"},
	{"POST", "/bots/:botId/bind", AuthzGateRepo, "绑定仓库（admin 档 + 方法内 Authorize；V12-b）"},
	{"DELETE", "/bots/:botId/bind", AuthzGateRepo, "解除绑定（admin 档 + 方法内 Authorize；V12-b）"},
	{"GET", "/bots/:botId/bindings", AuthzGateRowFilter, "绑定列表（read 档 + AuthorizeRowFilter；V12-b）"},
	{"POST", "/bots/:botId/dry-run", AuthzGateExempt, "Bot 试跑（admin 档；建 dry-run 任务；V12-c）"},
	{"GET", "/bot-templates", AuthzGateExempt, "内置模板清单（read 档）"},
	// —— V13-a Review Workflow 注册面：租户级实体，无仓库坐标；写 admin / 读 read ——
	{"POST", "/workflows", AuthzGateExempt, "创建工作流（admin 档；无仓库坐标）"},
	{"GET", "/workflows", AuthzGateExempt, "工作流列表（read 档；租户谓词）"},
	{"POST", "/workflows/import", AuthzGateExempt, "导入工作流（admin 档）"},
	{"GET", "/workflows/:workflowId", AuthzGateExempt, "工作流详情（read 档）"},
	{"PUT", "/workflows/:workflowId", AuthzGateExempt, "更新工作流（admin 档）"},
	{"DELETE", "/workflows/:workflowId", AuthzGateExempt, "软删除工作流（admin 档）"},
	{"POST", "/workflows/:workflowId/publish", AuthzGateExempt, "发布工作流版本（admin 档）"},
	{"POST", "/workflows/:workflowId/rollback", AuthzGateExempt, "回滚工作流版本（admin 档）"},
	{"POST", "/workflows/:workflowId/clone", AuthzGateExempt, "克隆工作流（admin 档）"},
	{"GET", "/workflows/:workflowId/export", AuthzGateExempt, "导出工作流配置（read 档）"},
	{"GET", "/workflows/:workflowId/versions", AuthzGateExempt, "工作流版本历史（read 档）"},
	{"POST", "/workflows/:workflowId/bind", AuthzGateRepo, "绑定仓库（admin 档 + 方法内 Authorize；V13-b）"},
	{"DELETE", "/workflows/:workflowId/bind", AuthzGateRepo, "解除绑定（admin 档 + 方法内 Authorize；V13-b）"},
	{"GET", "/workflows/:workflowId/bindings", AuthzGateRowFilter, "绑定列表（read 档 + AuthorizeRowFilter；V13-b）"},
	{"POST", "/workflows/:workflowId/dry-run", AuthzGateExempt, "工作流试跑（admin 档；建 dry-run 任务；V13-b）"},
	{"GET", "/workflow-templates", AuthzGateExempt, "工作流内置模板（read 档）"},
	// —— V13.3 HarnessProfile 注册面：租户级实体，无仓库坐标；写 admin / 读 read ——
	{"POST", "/harness-profiles", AuthzGateExempt, "创建执行画像（admin 档）"},
	{"GET", "/harness-profiles", AuthzGateExempt, "执行画像列表（read 档）"},
	{"GET", "/harness-profiles/:profileId", AuthzGateExempt, "执行画像详情（read 档）"},
	{"PUT", "/harness-profiles/:profileId", AuthzGateExempt, "更新执行画像（admin 档）"},
	{"DELETE", "/harness-profiles/:profileId", AuthzGateExempt, "软删除执行画像（admin 档）"},
	{"POST", "/harness-profiles/:profileId/publish", AuthzGateExempt, "发布执行画像版本（admin 档）"},
	{"POST", "/harness-profiles/:profileId/rollback", AuthzGateExempt, "回滚执行画像版本（admin 档）"},
	{"GET", "/harness-profiles/:profileId/versions", AuthzGateExempt, "执行画像版本历史（read 档）"},
	// —— #16 后半 ReviewPolicy 注册面：租户级实体 + 仓库坐标绑定；写 admin / 读 read ——
	{"POST", "/review-policies", AuthzGateExempt, "创建审查策略（admin 档）"},
	{"GET", "/review-policies", AuthzGateExempt, "审查策略列表（read 档）"},
	{"GET", "/review-policies/:policyId", AuthzGateExempt, "审查策略详情（read 档）"},
	{"PUT", "/review-policies/:policyId", AuthzGateExempt, "更新审查策略（admin 档）"},
	{"DELETE", "/review-policies/:policyId", AuthzGateExempt, "软删除审查策略（admin 档）"},
	{"POST", "/review-policies/:policyId/publish", AuthzGateExempt, "发布审查策略版本（admin 档）"},
	{"POST", "/review-policies/:policyId/rollback", AuthzGateExempt, "回滚审查策略版本（admin 档）"},
	{"GET", "/review-policies/:policyId/versions", AuthzGateExempt, "审查策略版本历史（read 档）"},
	{"PUT", "/repo-policy-binding", AuthzGateRepo, "绑定仓库坐标到策略（admin 档 + 方法内 Authorize，P2-3④）"},
	{"GET", "/repo-policy-binding", AuthzGateRepo, "查坐标绑定（read 档 + 方法内 Authorize，越仓 403，P2-3④）"},
	{"DELETE", "/repo-policy-binding", AuthzGateRepo, "解绑仓库坐标（admin 档 + 方法内 Authorize，P2-3④）"},
	{"GET", "/repo-policy-bindings", AuthzGateRowFilter, "按策略列绑定（AuthorizeRowFilter 行过滤，total=可见行，P2-3④）"},
	// —— T2 受控合并：坐标在查询串/body，仓库维度在方法内 Authorize 收口 ——
	{"GET", "/merges/eligibility", AuthzGateRepo, "合并资格只读查询（方法内 Authorize）"},
	{"POST", "/merges/preview", AuthzGateRepo, "合并候选预检（方法内 Authorize）"},
	{"POST", "/merges/confirm", AuthzGateExempt, "确认合并：仓库维度从 op 记录解析（方法内 Authorize）"},
	{"GET", "/merges/:opId", AuthzGateExempt, "合并操作查询：仓库维度从 op 记录解析"},
	{"POST", "/merges/reconcile", AuthzGateExempt, "合并读回对账：仓库维度从 op 记录解析"},
	// —— T3 修复审批票：坐标在查询串/body，仓库维度方法内收口 ——
	{"GET", "/fix-approvals", AuthzGateRepo, "列审批票（方法内 Authorize）"},
	{"POST", "/fix-approvals/decide", AuthzGateExempt, "裁决审批票：仓库维度从票记录解析"},
	// —— T4 修复推送 preview→confirm ——
	{"GET", "/fix-push/preview", AuthzGateRepo, "推送就绪预览（方法内 Authorize）"},
	{"POST", "/fix-push/confirm", AuthzGateExempt, "确认推送：仓库维度从任务记录解析"},
	// —— 审查问答（read 档；仓库维度方法内收口）——
	{"POST", "/ask", AuthzGateRepo, "审查问答（方法内 Authorize）"},
	{"GET", "/ask/review", AuthzGateRepo, "最新结论（方法内 Authorize）"},
	{"POST", "/ask/stream", AuthzGateRepo, "控制台流式问答（v9.5.0；方法内 Authorize）"},
	{"GET", "/ask/history", AuthzGateRepo, "控制台会话历史（v9.5.0；方法内 Authorize）"},
	{"POST", "/ask/session/clear", AuthzGateRepo, "控制台清空会话（v9.5.0；方法内 Authorize）"},
	// —— T5 多用户：登录/接受邀请公开（不挂 authMw）；其余会话面 ——
	{"POST", "/auth/login", AuthzGateExempt, "公开登录"},
	{"POST", "/auth/accept-invite", AuthzGateExempt, "公开接受邀请"},
	{"POST", "/auth/logout", AuthzGateExempt, "登出（会话维度，无仓）"},
	{"GET", "/auth/me", AuthzGateExempt, "身份+权限投影（无仓）"},
	{"GET", "/auth/members", AuthzGateExempt, "成员清单（v8.8.0；admin 角色在方法内判定，无仓）"},
	{"POST", "/auth/invites", AuthzGateExempt, "创建邀请（admin 角色在方法内判定）"},
	{"GET", "/auth/invites/history", AuthzGateExempt, "邀请历史（v8.8.2；admin 角色在方法内判定，无仓）"},
}

// AuthzMatrix 路由授权矩阵（只读导出：e2e 门禁测试与 IDL 路由清单对账用）。
// 合并 IDL 生成路由（routeAuthzMatrix）与 Register*Routes 手挂面（HandRouteList）
// ——授权门防漂移网必须罩住全部对外路由，手挂面此前是盲区。
func AuthzMatrix() []RouteAuthzRow {
	out := make([]RouteAuthzRow, 0, len(routeAuthzMatrix)+len(HandRouteList()))
	out = append(out, routeAuthzMatrix...)
	out = append(out, HandRouteList()...)
	return out
}
