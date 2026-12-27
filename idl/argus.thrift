// argus HTTP API IDL —— 路由唯一事实来源（docs/design/design.md §5）。
// v6.3.0 拆分：类型（enum/struct）按域拆入域文件，service 全部声明在 master（hz
// 只为 --idl 顶层文件的 service 生成路由，探针实锤；域文件共享单一 namespace
// go argus），model 按域文件拆、handler/router 归 biz/{handler,router}/argus/（此前 */api/）。
//
// 改路由后必跑：`make idl-gen`（hz update），生成物严禁手改（"DO NOT EDIT"
// 文件手改一次 hz update 即失真——TaskKind 枚举/duplicated 字段手改前科）；
// CI 有 idl-drift 门禁（hz update 后 git diff --exit-code），手改生成物必红。
// 生成物手写区（hz 保留、不被重写）：biz/handler/argus/*_service.go 函数体、
// biz/router/argus/middleware.go、biz/handler/argus/respond.go。
//
// 刻意不进 IDL 的路由（均有设计背书，勿私挂业务端点效仿）：
//   /healthz /readyz /version /metrics —— 基础设施探针/可观测（main.go registerCustom）
//   /mcp、/.well-known/agent.json      —— MCP streamable http 与 A2A 卡片，规范要求裸协议体
// /events 已于 v6.3.0 收编（task.thrift EventsService，响应空 struct、handler 体
// 保持 SSE 流式实现）；/ping（hz 脚手架遗留）已于 v3.189.0 删除。
//
// include 规则：域文件必须自行 include 它引用的类型文件（thrift 作用域无传递性），
// 共享 namespace（namespace go argus）下 thrift include 前缀只存在于 IDL 源，
// 生成的 Go 同包无前缀。
namespace go argus

include "task.thrift"
include "agents.thrift"
include "findings.thrift"
include "repo_settings.thrift"
include "webhook.thrift"
include "controlplane.thrift"
include "audit.thrift"
include "merge.thrift"
include "fix_approval.thrift"
include "fix_push.thrift"
include "auth.thrift"
include "ask.thrift"
include "console_options.thrift"
include "repo_info.thrift"
include "members.thrift"
include "reviewbot.thrift"
include "reviewflow.thrift"
include "hprofile.thrift"
include "rpolicy.thrift"
include "usage_cost.thrift"
service TaskService {
    task.CreateTaskResponse CreateTask(1: task.CreateTaskRequest request) (api.post="/tasks")
    task.GetTaskResponse GetTask(1: string taskId (api.path="taskId")) (api.get="/tasks/:taskId")
    task.ListTasksResponse ListTasks(1: task.ListTasksRequest request) (api.get="/tasks")
    // —— 2026-10-27 收编的手工注册业务面（原 router.go/main.go customizedRegister）——
    // 按 head SHA 查最近一次成功报告（v3.1），响应复用 task.GetTaskResponse。
    task.GetTaskResponse ReportByRef(1: string ref (api.path="ref")) (api.get="/reports/:ref")
    // 本月各仓库 token 用量与预算水位（v3.1）。
    task.UsageMonthlyResponse UsageMonthly() (api.get="/usage/monthly")
    // 审查概览聚合（v3.88.0，按仓任务量/verdict 分布/抑制计数）。
    task.StatsOverviewResponse StatsOverview(1: task.StatsOverviewRequest request) (api.get="/stats/overview")
    // 任务影响面交互视图（v3.183.0）。
    task.TaskImpactResponse TaskImpact(1: string taskId (api.path="taskId")) (api.get="/tasks/:taskId/impact")
    // 任务阶段时间线（v8.6 控制台可观测面）：stage/done 动态 JSON，零 LLM。
    task.TaskStagesResponse TaskStages(1: string taskId (api.path="taskId")) (api.get="/tasks/:taskId/stages")
    // 仓库级代码地图（v5.6.2）：整仓目录依赖图自包含交互 HTML（浅克隆+TTL 缓存）。
    task.RepoMapResponse RepoMap(1: string owner (api.query="owner"), 2: string repo (api.query="repo"), 3: optional string platform (api.query="platform")) (api.get="/repos/map")
    // 健康报告查询面（v3.13.0，与周期 IM 推送同数据源）。
    task.HealthReportResponse HealthReport() (api.get="/reports/health")
    // 质量控制台（#27，v7.1 生产运营）：误报/插件表现/Token 消费/失败原因
    // 聚合 HTML 页——数据来自既有 stats/usage/Registry 面，零新表。
    task.QualityConsoleResponse QualityConsole() (api.get="/console")
}

service FindingFeedbackService {
    findings.SuppressFindingResponse SuppressFinding(1: findings.SuppressFindingRequest request) (api.post="/findings/suppress")
    // 恢复被抑制意见（v3.131.0）：admin 档 token（service 层 scope 二次判定，fail-closed）。
    findings.RestoreFindingResponse RestoreFinding(1: findings.RestoreFindingRequest request) (api.post="/findings/restore")
    // 意见治理台（v8.5.0）：按仓跨 PR 列 finding_prints（read 档 + 仓库维度判定）。
    // 响应动态 JSON（findings/total），IDL 只承载路由契约。
    findings.ListFindingsResponse ListFindings(1: string platform (api.query="platform"),
        2: string owner (api.query="owner"),
        3: string repo (api.query="repo"),
        4: optional string status (api.query="status"),
        5: optional i32 limit (api.query="limit")) (api.get="/findings")
}

service WebhookService {
    webhook.WebhookResponse Receive(1: string platform (api.path="platform")) (api.post="/webhook/:platform")
}

// —— v3.189.0 收编：v3.187.0 散落 router.go 手挂的按仓配置路由（原
// customizedRegister 四行）——
service RepoSettingsService {
    // 全部按仓配置（观测面，read 档）。
    repo_settings.RepoSettingsResponse RepoSettingsList() (api.get="/repo-settings")
    // 单仓配置视图（覆盖集 + 全局生效值，read 档）。
    repo_settings.RepoSettingsResponse RepoSettingsGet(1: string platform (api.path="platform"),
        2: string owner (api.path="owner"),
        3: string repo (api.path="repo")) (api.get="/repo-settings/:platform/:owner/*repo")
    // 写入单仓覆盖（admin 档由 requiredScope 收口）：body 为 reposettings.Settings
    // JSON 原始字节透传（DisallowUnknownFields 严格校验在 service 层 Parse，
    // 不经 IDL struct 绑定），上限 4KB。
    repo_settings.RepoSettingsResponse RepoSettingsPut(1: string platform (api.path="platform"),
        2: string owner (api.path="owner"),
        3: string repo (api.path="repo")) (api.put="/repo-settings/:platform/:owner/*repo")
    // 移除单仓覆盖（admin 档；幂等）。
    repo_settings.RepoSettingsResponse RepoSettingsDelete(1: string platform (api.path="platform"),
        2: string owner (api.path="owner"),
        3: string repo (api.path="repo")) (api.delete="/repo-settings/:platform/:owner/*repo")
}

// —— ListAgents 由 TaskService 归位 AgentService（v6.3.0 拆分）——
// ShareService share 面运维（#91）：令牌撤销。独立 service 块——hz update
// 对既有 service 的新方法不补路由（模型照生成，路由静默跳过，实锤），新
// service 块则全量生成（RepoSettingsService 先例）。
service ShareService {
    // 撤销 share 令牌（admin 档由 /controlplane 前缀收口 requiredScope）。
    // subject = 任务 ID（影响面域）或 "platform:owner/repo"（repo-map 域）。
    controlplane.ControlPlaneRevokeShareResponse RevokeShare(
        1: controlplane.ControlPlaneRevokeShareRequest request)
        (api.post="/controlplane/shares/revoke")
}

service AgentService {
    agents.ListAgentsResponse ListAgents(1: agents.ListAgentsRequest request) (api.get="/agents")
}

// —— v9.4.0 /agents 能力开关（admin 档：requiredScope 显式 case + 方法级二次判定）——
// 新 service 块（hz 既有 service 新方法不补路由，RepoSettings/ShareService 先例）。
service AgentControlService {
    // 插件启用/停用覆盖行写入（effective = 装配 ∧ 覆盖；双副本 dispatch/ListAgents
    // 读同源 DB，立即生效、重启不丢）。
    agents.SetAgentEnabledResponse SetAgentEnabled(
        1: agents.SetAgentEnabledRequest request) (api.post="/agents/set-enabled")
}

// —— v6.3.0 收编（原 router.go customizedRegister 手挂）——
service EventsService {
    // /events SSE 任务进度流（v3.1）。
    // v6.3.0 收编进 IDL：响应空 struct 仅作路由声明锚点，
    // handler 体保持 SSE 流式实现。
    task.EventsResponse Events() (api.get="/events")
}

// —— #48 控制面人工介入（admin-only；取 kernel controlplane「模式」，类型本域
// 定义，不把 kernel Plane/taskboard/tenant 绑进域模型）——
service ControlPlaneService {
    // 列出 uncertain 副作用（key/resource/reason/updated_at/retry_safety）。
    controlplane.ControlPlaneListEffectsResponse ListUncertainEffects()
        (api.get="/controlplane/side-effects")
    // 人工裁决 unknown（applied/not-applied + force_retryable）。
    controlplane.ControlPlaneResolveResponse ResolveUncertainEffect(
        1: controlplane.ControlPlaneResolveRequest request)
        (api.post="/controlplane/side-effects/resolve")
    // 列出活跃 side-effect 资源租约（resource/holder/fence/expires_at）。
    controlplane.ControlPlaneListLeasesResponse ListLeases()
        (api.get="/controlplane/leases")
    // 强制释放资源租约（资源行 + 该资源未裁决执行意图）。
    controlplane.ControlPlaneReleaseLeaseResponse ReleaseLease(
        1: controlplane.ControlPlaneReleaseLeaseRequest request)
        (api.post="/controlplane/leases/release")
    // 终止任务（立即 failed、取消自动重试；在途执行在检查点停止产生副作用）。
    controlplane.ControlPlaneCancelTaskResponse CancelTask(
        1: controlplane.ControlPlaneCancelTaskRequest request)
        (api.post="/controlplane/tasks/cancel")
}

// —— G6 评测模式控制面（dry-run 置/清；admin-only）——
// 独立 service 块：hz update 对既有 service 新方法不补路由（上方注释实锤），
// 新 service 块全量生成（MergeService/ShareService 先例）。
service TaskDryRunService {
    // 置/清任务评测模式：pending/running 可切、终态拒绝（storage 语义）。
    // dry_run=true = 分析照跑、结果照存，不回帖不施加外部副作用。
    controlplane.ControlPlaneSetDryRunResponse SetTaskDryRun(
        1: controlplane.ControlPlaneSetDryRunRequest request)
        (api.post="/controlplane/tasks/dry-run")
}

// —— G11 控制面审计查询面（admin-only，只读）——
// 独立 service 块（hz 对既有 service 新方法不补路由，新 service 块全量生成）。
service AuditService {
    // 按动作/时间过滤回看持久化审计行（created_at 倒序；limit 缺省 50 上限 200）。
    audit.ListAuditsResponse ListAudits(1: audit.ListAuditsRequest request)
        (api.get="/audit")
}

// —— 受控合并（T2 合并资格门；admin-only，preview→confirm 两阶段）——
// 独立 service 块：hz update 对既有 service 新方法不补路由（argus.thrift 注释
// 实锤），新 service 块全量生成（ShareService/RepoSettingsService 先例）。
service MergeService {
    // 只读资格查询（不建操作、不写远端；fail-closed 判定全量透出）。
    merge.MergeEligibilityResponse MergeEligibility(
        1: merge.MergeEligibilityRequest request)
        (api.get="/merges/eligibility")
    // 创建合并候选：资格门通过才落 pending op 并绑定 expected_remote_head。
    merge.MergePreviewResponse MergePreview(
        1: merge.MergePreviewRequest request)
        (api.post="/merges/preview")
    // 确认合并：重读远端 + 经副作用闸执行 MergeCR；绑定 head 不一致拒绝。
    merge.MergeConfirmResponse MergeConfirm(
        1: merge.MergeConfirmRequest request)
        (api.post="/merges/confirm")
    // 查询合并操作状态。
    merge.MergeGetResponse MergeGet(1: string opId (api.path="opId"))
        (api.get="/merges/:opId")
    // 读回对账 uncertain 操作（平台实际状态幂等定案）。
    merge.MergeReconcileResponse MergeReconcile(
        1: merge.MergeReconcileRequest request)
        (api.post="/merges/reconcile")
}

// —— 高危修复审批票（T3；admin-only）——
service FixApprovalService {
    // 按 PR 列审批票（懒生成：请求时 Ensure 当前 head 高危票）。
    fix_approval.FixApprovalListResponse ListFixApprovals(
        1: fix_approval.FixApprovalListRequest request)
        (api.get="/fix-approvals")
    // 裁决一张 pending 票（approved | rejected）。
    fix_approval.FixApprovalDecideResponse DecideFixApproval(
        1: fix_approval.FixApprovalDecideRequest request)
        (api.post="/fix-approvals/decide")
}

// —— 修复推送 preview→confirm（T4；ARGUS_FIX_PUSH=confirm）——
service FixPushService {
    // 只读预览：任务就绪态 + 待审批票数（不执行远端写）。
    fix_push.FixPushPreviewResponse FixPushPreview(
        1: fix_push.FixPushPreviewRequest request)
        (api.get="/fix-push/preview")
    // 确认推送：绑定 task_id + expected_remote_head（陈旧拒绝；经审批门+副作用闸）。
    fix_push.FixPushConfirmResponse FixPushConfirm(
        1: fix_push.FixPushConfirmRequest request)
        (api.post="/fix-push/confirm")
}

// —— 多用户最小集（T5：登录/邀请/权限投影）——
service AuthService {
    // 登录（公开；签发会话 token，scope=角色投影）。
    auth.AuthLoginResponse AuthLogin(1: auth.AuthLoginRequest request)
        (api.post="/auth/login")
    // 登出（撤销当前 Bearer 会话）。
    auth.AuthLogoutResponse AuthLogout(1: auth.AuthLogoutRequest request)
        (api.post="/auth/logout")
    // 当前身份 + my_permissions（需登录）。
    auth.AuthMeResponse AuthMe()
        (api.get="/auth/me")
    // 创建邀请（admin；永不授予 admin 角色）。
    auth.AuthInviteResponse AuthInvite(1: auth.AuthInviteRequest request)
        (api.post="/auth/invites")
    // 接受邀请（公开）。
    auth.AuthAcceptInviteResponse AuthAcceptInvite(1: auth.AuthAcceptInviteRequest request)
        (api.post="/auth/accept-invite")
}

// —— 审查问答 HTTP 面（与 MCP ask_argus 同源；read 档）——
service AskService {
    // 最新结论（question 空）或基于报告追问（question 非空）。
    ask.AskReviewResponse AskReview(1: ask.AskReviewRequest request)
        (api.post="/ask")
    // GET 语义糖：只取最新审查结论。
    ask.AskReviewResponse AskLatest(1: ask.AskLatestRequest request)
        (api.get="/ask/review")
}

// —— 控制台问答工作台（v9.5.0；read 档）——
// 独立 service 块：hz update 对既有 service 新方法不补路由（AskService 注释
// 同款实锤），新块全量生成（ConsoleOptionsService/AgentControlService 先例）。
service ConsoleAskService {
    // 流式问答（SSE 响应；帧协议见 docs/design/console-ask-workbench-design.md）。
    ask.ConsoleAskStreamResponse ConsoleAskStream(1: ask.ConsoleAskStreamRequest request)
        (api.post="/ask/stream")
    // 会话历史回灌（turns + summary；24h TTL 新话题语义同评论面）。
    ask.ConsoleAskHistoryResponse ConsoleAskHistory(1: ask.ConsoleAskHistoryRequest request)
        (api.get="/ask/history")
    // 清空当前用户该 PR 的会话（真删 qa_sessions 行）。
    ask.ConsoleAskClearResponse ConsoleAskSessionClear(1: ask.ConsoleAskClearRequest request)
        (api.post="/ask/session/clear")
}

// —— 控制台选项聚合面（v8.7.0）：前端下拉单源数据面 ——
// 独立 service 块：hz update 对既有 service 新方法不补路由（argus.thrift 注释
// 实锤），新 service 块全量生成（ShareService/RepoSettingsService 先例）。
service ConsoleOptionsService {
    // 下拉选项聚合：platforms/kinds/statuses 词表 + repos 登记清单（行过滤同
    // statsOverview：AuthorizeRowFilter + 调用方租户谓词）。
    console_options.ConsoleOptionsResponse ConsoleOptions() (api.get="/console/options")
}

// —— 仓库信息面（v8.8.0）：分支清单（平台 SDK BranchManager）——
// 独立 service 块：hz update 对既有 service 新方法不补路由（实锤），新建块全量生成。
service RepoInfoService {
    // 仓库分支名清单 + 默认分支（read 档；方法内仓库维度 Authorize）。
    repo_info.RepoBranchesResponse RepoBranches(1: repo_info.RepoBranchesRequest request)
        (api.get="/repos/branches")
}

// —— 实例成员面（v8.8.0）：成员清单（admin 面，凭证零投影）——
service MembersService {
    // 成员用户名/角色/创建时间清单（admin 角色在方法内判定）。
    members.MembersResponse Members() (api.get="/auth/members")
}

// —— PR/MR 列表面（v8.8.1）：控制台「PR 号下拉」数据源（平台 ChangeRequest 面）——
// 独立 service 块：hz update 对既有 service 新方法不补路由（实锤）。
service RepoCRService {
    // 仓库内 PR/MR 列表（read 档；默认 opened，方法内仓库维度 Authorize）。
    repo_info.RepoCRsResponse RepoCRs(1: repo_info.RepoCRsRequest request)
        (api.get="/repos/crs")
}

// —— 邀请历史面（v8.8.2）：admin 管理面邀请清单（token 零投影）——
service InviteHistoryService {
    // 邀请历史（状态派生 pending|used|expired；admin 角色在方法内判定）。
    auth.InvitesResponse InviteHistory() (api.get="/auth/invites/history")
}

// —— ReviewBot 注册面（V12-a）：写 admin / 读 read ——
// 配置体（create/update/import）是原始 JSON + 服务层 bot.ParseConfig 严格校验
// （与 /repo-settings 同范式），不在 IDL 重复定义配置结构。
// 独立 service 块：hz update 对既有 service 新方法不补路由（实锤）。
service ReviewBotService {
    reviewbot.CreateReviewBotResponse CreateReviewBot() (api.post="/bots")
    reviewbot.UpdateReviewBotResponse UpdateReviewBot(
        1: string botId (api.path="botId")) (api.put="/bots/:botId")
    reviewbot.GetReviewBotResponse GetReviewBot(
        1: string botId (api.path="botId")) (api.get="/bots/:botId")
    reviewbot.ListReviewBotsResponse ListReviewBots(
        1: reviewbot.ListReviewBotsRequest request) (api.get="/bots")
    reviewbot.DeleteReviewBotResponse DeleteReviewBot(
        1: string botId (api.path="botId")) (api.delete="/bots/:botId")
    reviewbot.PublishReviewBotResponse PublishReviewBot(
        1: string botId (api.path="botId"),
        2: optional string note (api.query="note")) (api.post="/bots/:botId/publish")
    reviewbot.RollbackReviewBotResponse RollbackReviewBot(
        1: string botId (api.path="botId"),
        2: i32 version (api.query="version"),
        3: optional string note (api.query="note")) (api.post="/bots/:botId/rollback")
    reviewbot.CloneReviewBotResponse CloneReviewBot(
        1: string botId (api.path="botId"),
        2: string slug (api.query="slug"),
        3: optional string name (api.query="name")) (api.post="/bots/:botId/clone")
    reviewbot.ExportReviewBotResponse ExportReviewBot(
        1: string botId (api.path="botId")) (api.get="/bots/:botId/export")
    reviewbot.ImportReviewBotResponse ImportReviewBot(
        1: optional string slug (api.query="slug"),
        2: optional string name (api.query="name")) (api.post="/bots/import")
    reviewbot.ListBotTemplatesResponse ListBotTemplates() (api.get="/bot-templates")
    reviewbot.ListReviewBotVersionsResponse ListReviewBotVersions(
        1: string botId (api.path="botId"),
        2: optional i32 limit (api.query="limit"),
        3: optional i32 offset (api.query="offset")) (api.get="/bots/:botId/versions")
    // —— V12-b 仓库绑定 ——
    reviewbot.BindReviewBotResponse BindReviewBot(
        1: string botId (api.path="botId"),
        2: string platform (api.query="platform"),
        3: string owner (api.query="owner"),
        4: string repo (api.query="repo"),
        5: optional i32 priority (api.query="priority")) (api.post="/bots/:botId/bind")
    reviewbot.DeleteReviewBotBindingResponse UnbindReviewBot(
        1: string botId (api.path="botId"),
        2: string platform (api.query="platform"),
        3: string owner (api.query="owner"),
        4: string repo (api.query="repo")) (api.delete="/bots/:botId/bind")
    reviewbot.ListReviewBotBindingsResponse ListReviewBotBindings(
        1: string botId (api.path="botId")) (api.get="/bots/:botId/bindings")
    // —— V12-c Bot Dry Run（异步 dry-run 任务，零平台副作用）——
    reviewbot.DryRunReviewBotResponse DryRunReviewBot(
        1: string botId (api.path="botId"),
        2: string platform (api.query="platform"),
        3: string owner (api.query="owner"),
        4: string repo (api.query="repo"),
        5: string number (api.query="number")) (api.post="/bots/:botId/dry-run")
}

// ReviewWorkflowService —— V13-a Review Workflow 注册面（配置体走原始 JSON +
// 服务层 reviewflow.ParseConfig 严格校验；读 read / 写 admin）。
service ReviewWorkflowService {
    reviewflow.CreateReviewWorkflowResponse CreateReviewWorkflow()
        (api.post="/workflows")
    reviewflow.UpdateReviewWorkflowResponse UpdateReviewWorkflow(
        1: string workflowId (api.path="workflowId")) (api.put="/workflows/:workflowId")
    reviewflow.GetReviewWorkflowResponse GetReviewWorkflow(
        1: string workflowId (api.path="workflowId")) (api.get="/workflows/:workflowId")
    reviewflow.ListReviewWorkflowsResponse ListReviewWorkflows(
        1: optional string status (api.query="status"),
        2: optional string query (api.query="query"),
        3: optional i32 limit (api.query="limit"),
        4: optional i32 offset (api.query="offset")) (api.get="/workflows")
    reviewflow.DeleteReviewWorkflowResponse DeleteReviewWorkflow(
        1: string workflowId (api.path="workflowId")) (api.delete="/workflows/:workflowId")
    reviewflow.PublishReviewWorkflowResponse PublishReviewWorkflow(
        1: string workflowId (api.path="workflowId"),
        2: optional string note (api.query="note")) (api.post="/workflows/:workflowId/publish")
    reviewflow.RollbackReviewWorkflowResponse RollbackReviewWorkflow(
        1: string workflowId (api.path="workflowId"),
        2: i32 version (api.query="version"),
        3: optional string note (api.query="note")) (api.post="/workflows/:workflowId/rollback")
    reviewflow.CloneReviewWorkflowResponse CloneReviewWorkflow(
        1: string workflowId (api.path="workflowId"),
        2: optional string slug (api.query="slug"),
        3: optional string name (api.query="name")) (api.post="/workflows/:workflowId/clone")
    reviewflow.ExportReviewWorkflowResponse ExportReviewWorkflow(
        1: string workflowId (api.path="workflowId")) (api.get="/workflows/:workflowId/export")
    reviewflow.ImportReviewWorkflowResponse ImportReviewWorkflow(
        1: optional string slug (api.query="slug"),
        2: optional string name (api.query="name")) (api.post="/workflows/import")
    reviewflow.ListReviewWorkflowTemplatesResponse ListReviewWorkflowTemplates()
        (api.get="/workflow-templates")
    reviewflow.ListReviewWorkflowVersionsResponse ListReviewWorkflowVersions(
        1: string workflowId (api.path="workflowId"),
        2: optional i32 limit (api.query="limit"),
        3: optional i32 offset (api.query="offset")) (api.get="/workflows/:workflowId/versions")
    // —— V13-b 仓库绑定（与 Bot 绑定互斥）——
    reviewflow.BindReviewWorkflowResponse BindReviewWorkflow(
        1: string workflowId (api.path="workflowId"),
        2: string platform (api.query="platform"),
        3: string owner (api.query="owner"),
        4: string repo (api.query="repo"),
        5: optional i32 priority (api.query="priority")) (api.post="/workflows/:workflowId/bind")
    reviewflow.DeleteReviewWorkflowBindingResponse UnbindReviewWorkflow(
        1: string workflowId (api.path="workflowId"),
        2: string platform (api.query="platform"),
        3: string owner (api.query="owner"),
        4: string repo (api.query="repo")) (api.delete="/workflows/:workflowId/bind")
    reviewflow.ListReviewWorkflowBindingsResponse ListReviewWorkflowBindings(
        1: string workflowId (api.path="workflowId")) (api.get="/workflows/:workflowId/bindings")
    // —— V13-b Workflow Dry Run（异步任务，零副作用）——
    reviewflow.DryRunReviewWorkflowResponse DryRunReviewWorkflow(
        1: string workflowId (api.path="workflowId"),
        2: string platform (api.query="platform"),
        3: string owner (api.query="owner"),
        4: string repo (api.query="repo"),
        5: string number (api.query="number")) (api.post="/workflows/:workflowId/dry-run")
}

// HarnessProfileService —— V13.3 HarnessProfile 注册面（配置体走原始 JSON +
// 服务层 hprofile.ParseConfig 严格校验；读 read / 写 admin；model 为保留位，
// 非空在服务层拒绝）。
service HarnessProfileService {
    hprofile.CreateHarnessProfileResponse CreateHarnessProfile()
        (api.post="/harness-profiles")
    hprofile.ListHarnessProfilesResponse ListHarnessProfiles(
        1: optional string status (api.query="status"),
        2: optional string harness (api.query="harness"),
        3: optional string query (api.query="query"),
        4: optional i32 limit (api.query="limit"),
        5: optional i32 offset (api.query="offset")) (api.get="/harness-profiles")
    hprofile.GetHarnessProfileResponse GetHarnessProfile(
        1: string profileId (api.path="profileId")) (api.get="/harness-profiles/:profileId")
    hprofile.UpdateHarnessProfileResponse UpdateHarnessProfile(
        1: string profileId (api.path="profileId")) (api.put="/harness-profiles/:profileId")
    hprofile.DeleteHarnessProfileResponse DeleteHarnessProfile(
        1: string profileId (api.path="profileId")) (api.delete="/harness-profiles/:profileId")
    hprofile.PublishHarnessProfileResponse PublishHarnessProfile(
        1: string profileId (api.path="profileId"),
        2: optional string note (api.query="note")) (api.post="/harness-profiles/:profileId/publish")
    hprofile.RollbackHarnessProfileResponse RollbackHarnessProfile(
        1: string profileId (api.path="profileId"),
        2: i32 version (api.query="version"),
        3: optional string note (api.query="note")) (api.post="/harness-profiles/:profileId/rollback")
    hprofile.ListHarnessProfileVersionsResponse ListHarnessProfileVersions(
        1: string profileId (api.path="profileId"),
        2: optional i32 limit (api.query="limit"),
        3: optional i32 offset (api.query="offset")) (api.get="/harness-profiles/:profileId/versions")
}

// ReviewPolicy 审查策略服务（#16 后半 / V13.4 批次 2）。配置体走原始 JSON +
// 服务层 rpolicy.ParseConfig 严格校验；读 read / 写 admin；绑定路由与策略
// 同服务（坐标绑定编排与信任锚在 service 层）。
service ReviewPolicyService {
    rpolicy.CreateReviewPolicyResponse CreateReviewPolicy() (api.post="/review-policies")
    rpolicy.ListReviewPoliciesResponse ListReviewPolicies(
        1: optional string status (api.query="status"),
        2: optional string query (api.query="query"),
        3: optional i32 limit (api.query="limit"),
        4: optional i32 offset (api.query="offset")) (api.get="/review-policies")
    rpolicy.GetReviewPolicyResponse GetReviewPolicy(
        1: string policyId (api.path="policyId")) (api.get="/review-policies/:policyId")
    rpolicy.UpdateReviewPolicyResponse UpdateReviewPolicy(
        1: string policyId (api.path="policyId")) (api.put="/review-policies/:policyId")
    rpolicy.DeleteReviewPolicyResponse DeleteReviewPolicy(
        1: string policyId (api.path="policyId")) (api.delete="/review-policies/:policyId")
    rpolicy.PublishReviewPolicyResponse PublishReviewPolicy(
        1: string policyId (api.path="policyId"),
        2: optional string note (api.query="note")) (api.post="/review-policies/:policyId/publish")
    rpolicy.RollbackReviewPolicyResponse RollbackReviewPolicy(
        1: string policyId (api.path="policyId"),
        2: i32 version (api.query="version"),
        3: optional string note (api.query="note")) (api.post="/review-policies/:policyId/rollback")
    rpolicy.ListReviewPolicyVersionsResponse ListReviewPolicyVersions(
        1: string policyId (api.path="policyId"),
        2: optional i32 limit (api.query="limit"),
        3: optional i32 offset (api.query="offset")) (api.get="/review-policies/:policyId/versions")
    rpolicy.UpsertReviewPolicyBindingResponse UpsertReviewPolicyBinding(
        1: rpolicy.UpsertReviewPolicyBindingRequest request) (api.put="/repo-policy-binding")
    rpolicy.GetReviewPolicyBindingResponse GetReviewPolicyBinding(
        1: string platform (api.query="platform"),
        2: string owner (api.query="owner"),
        3: string repo (api.query="repo")) (api.get="/repo-policy-binding")
    rpolicy.DeleteReviewPolicyBindingResponse DeleteReviewPolicyBinding(
        1: string platform (api.query="platform"),
        2: string owner (api.query="owner"),
        3: string repo (api.query="repo")) (api.delete="/repo-policy-binding")
    rpolicy.ListReviewPolicyBindingsResponse ListReviewPolicyBindings(
        1: string policyId (api.query="policy_id"),
        2: optional i32 limit (api.query="limit"),
        3: optional i32 offset (api.query="offset")) (api.get="/repo-policy-bindings")
}

// —— #354 成本与配额视图读面（V12 余项；read 档 + 仓库行过滤）——
// 独立 service 块（hz 对既有 service 新方法不补路由，RepoSettingsService 先例）。
service UsageCostService {
    // 按仓库 / Bot / 工作流步骤展示成本与预算占用（三账口径同 /usage/monthly）。
    usage_cost.UsageCostResponse UsageCost(
        1: optional string month (api.query="month")) (api.get="/usage/cost")
}
// —— V14-b 接管协议（canDecide 档；独立 service 块：hz 对既有 service 新方法
// 不补路由，新块全量生成）——
service TaskHandoffService {
    // 主动接管运行中任务：租约 epoch+1 并置接管标记，任务回 pending 由接管方
    // 重跑；旧执行体下个续约/围栏点被拒即优雅退场（不硬杀），审计落 control_plane_audits。
    task.TaskHandoffResponse HandoffTask(
        1: string taskId (api.path="taskId"),
        2: optional string to (api.query="to"),
        3: optional string reason (api.query="reason")) (api.post="/tasks/:taskId/handoff")
}

// —— V14-d 执行事件持久化补读（任务读面同档鉴权 + 租户约束）——
service TaskEventsService {
    // 按游标补读持久化执行事件（after = 最后消费的 seq，空/0 = 从头）；
    // 游标过旧返回 truncated 哨兵（不静默丢）。
    task.TaskEventsResponse ListTaskEvents(
        1: string taskId (api.path="taskId"),
        2: optional i64 after (api.query="after")) (api.get="/tasks/:taskId/events")
}
