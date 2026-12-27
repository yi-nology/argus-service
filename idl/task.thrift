// task.thrift —— 任务域类型文件：TaskKind 枚举 + 任务/报告/用量/概览/影响面/地图 DTO
// + EventsResponse（/events 路由锚点，service 声明在 master argus.thrift）。
// 共享 namespace go argus（master idl/argus.thrift include 收口）；model 生成 biz/model/argus/task.go。
namespace go argus
include "findings.thrift"
enum TaskKind {
    REQUIREMENT_COMPLIANCE = 0,
    CODE_REVIEW            = 1,
    VISUAL_CHECK           = 2,
    DESCRIBE               = 3,  // v3.71.0 写作面：PR 描述生成
    CHANGELOG              = 4,  // v3.71.0 写作面：changelog 条目
    CI_ANALYSIS            = 5,  // v3.72.0：CI 失败日志归因
    // diff_preview（v3.123.0 本地 diff 预审）刻意不入此枚举：内部任务由 MCP
    // review_diff_async 创建（platform=local、四元组空），不具 POST /tasks 的
    // PR 语义；词表单源在 domain/taskkind.go，经 service.kindIDLTable 映射。
}

struct CreateTaskRequest {
    1: required TaskKind kind,
    2: required string platform,
    3: required string owner,
    4: required string repo,
    5: required string number,
    6: optional map<string, string> artifacts,
    // G6 评测模式：分析照跑、结果照存（findings/报告/指标不受影响），
    // 不回帖、不施加任何外部副作用——「先看结论再决定要不要发」的安全形态。
    7: optional bool dry_run,
}

struct CreateTaskResponse {
    1: required string taskId,
    2: required string status,
    3: optional bool duplicated,  // 命中在飞任务幂等返回（v3.8.0）：同 PR 已有在飞任务时 true
}

struct GetTaskResponse {
    1: required string taskId,
    2: required string status,
    3: optional string verdict,
    4: optional list<findings.Finding> findings,
    // 5: 编号保留——曾为 reportRef（v3.1 "报告落存储后按 ref 查询"预留），实现
    //    从未赋值，2026-10-27 收敛时移除；编号不复用，防旧客户端串字段。
    6: optional string failReason,
    7: optional string report,
    8: optional string debug,       // ARGUS_DEBUG=1 时的阶段产物（R1 spec/R2 摘要/R3 原始输出）
    // 9/10/11 回复控制结果（v8.5.0）：poster 出口实际结果与静默条数——
    // 控制台据此回答「为什么这轮没回帖 / 报告为什么少了几条」。
    9: optional string replyState,  // posted|throttled；空=未达回帖出口（失败/取消/stale）
    10: optional i32 silencedFloor, // 低于仓级级别地板被静默的条数
    11: optional i32 silencedCap,   // 超出仓级数量上限被静默的条数
    // 12-21 任务元数据（v8.6.3）：详情页此前只能从路径拿 taskId，PR 坐标/head/
    // 创建时间等全缺（前端标题曾渲染 undefined）。与 ListTasks 的 TaskSummary
    // 同源同语义；createdAt/updatedAt 为 Unix 秒。
    12: optional string platform,
    13: optional string owner,
    14: optional string repo,
    15: optional string number,
    16: optional string headSha,
    17: optional string kind,
    18: optional string fixStatus,
    19: optional i64 tokensUsed,
    20: optional i64 createdAt,
    21: optional i64 updatedAt,
    // 22: 任务自由载荷（G12 人工复核者等运行期回填的元数据；创建面 artifacts 同源）。
    22: optional map<string, string> artifacts,
}

struct ListTasksRequest {
    1: optional string status (api.query="status"),  // pending|running|done|failed|stale，空=全部
    2: optional i32 limit (api.query="limit"),       // 默认 20，上限 100
    // v8.8.2 控制台筛选面：仓库三元组/类型/关键词（全部可选，零值不过滤）。
    3: optional string platform (api.query="platform"),
    4: optional string owner (api.query="owner"),
    5: optional string repo (api.query="repo"),
    6: optional string kind (api.query="kind"),      // canonical kind 词表（domain/taskkind）
    7: optional string q (api.query="q"),            // 关键词：id/number/head_sha 模糊
}

struct TaskSummary {
    1: required string taskId,
    2: required string status,
    3: required string kind,
    4: required string platform,
    5: required string owner,
    6: required string repo,
    7: required string number,
    8: optional string headSha,
    9: optional string verdict,
    10: required i64 createdAt,     // Unix 秒
}

struct ListTasksResponse {
    1: required list<TaskSummary> tasks,
}

// StatsOverviewRequest 审查概览聚合入参（v3.88.0，仪表盘数据面）：四参全缺省
// = 全仓全时段。
struct StatsOverviewRequest {
    1: optional string platform (api.query="platform"),
    2: optional string owner (api.query="owner"),
    3: optional string repo (api.query="repo"),
    4: optional i32 days (api.query="days"),  // 统计窗口天数
}

// UsageMonthlyResponse data 为动态聚合（month/total/budget/repos[]，snake_case
// JSON key 以 service.UsageMonthly 实现为准）——不落死字段防漂移，IDL 只承载
// 路由与存在性契约。下同（Stats/Health/Impact）。
struct UsageMonthlyResponse {}

struct StatsOverviewResponse {}

// TaskImpactResponse 响应为自包含交互 HTML（c.Data 直写 text/html，无 JSON 信封）。
struct TaskImpactResponse {}

struct RepoMapResponse {} // 仓库级代码地图（v5.6.2）：自包含交互 HTML 直写（同 TaskImpact，无 JSON 信封）。

struct HealthReportResponse {}

// TaskStagesResponse 任务阶段时间线（v8.6 控制台可观测面）：动态 JSON
// （task_id/status/verdict/stages[{stage,done}]）——IDL 只承载路由契约
// （同 StatsOverview/UsageMonthly 口径）。
struct TaskStagesResponse {}

// QualityConsoleResponse 质量控制台页（#27，v7.1 生产运营）：自包含 HTML
// 直写（同 TaskImpact，无 JSON 信封）——误报/插件表现/Token 消费/失败原因
// 聚合视图；数据全部来自既有 stats/usage/Registry 聚合面，零新表。
struct QualityConsoleResponse {}


struct EventsResponse {}

// TaskHandoffResponse 主动接管回执（V14-b）：交接后任务回 pending、租约 epoch
// 前进一次（接管方领取时再 +1）；handoff_from/to/epoch 同时写入任务 artifacts。
struct TaskHandoffResponse {
    1: required string taskId,
    2: required string status,      // pending
    3: optional string handoffFrom, // 原持有者 RunnerID
    4: optional string handoffTo,   // 目标副本提示（空 = 任意）
    5: optional i64 epoch,          // 交接后的租约 epoch
}

// TaskEvent 一条持久化执行事件（V14-d 断连补读面）：seq 任务级单调递增、
// 不跳号；payload 为原始事件字节的 UTF-8 文本（空载荷为空串）。
struct TaskEvent {
    1: required i64 seq,
    2: required string type,       // started|output|tool|finished|failed|truncated
    3: optional i64 at,            // Unix 毫秒
    4: optional string payload,
}

// TaskEventsResponse GET /tasks/:taskId/events 游标补读结果。
struct TaskEventsResponse {
    1: required list<TaskEvent> events, // 升序；游标过旧时首条为 truncated 哨兵
    2: optional bool truncated,         // 游标过旧（历史已被裁剪，非静默丢失）
    3: optional i64 nextAfter,          // 本次返回的最大 seq（下一次补读游标）
}

