// reviewbot.thrift —— ReviewBot 注册面（V12-a）：Bot 响应投影、版本、模板。
// 配置体（create/update/import）走原始 JSON + 服务层 bot.ParseConfig 严格校验
// （与 /repo-settings 同范式），不在 IDL 里重复定义配置结构。
// service 声明在 master idl/argus.thrift。
namespace go argus

// BotTriggers 条件触发投影。
struct BotTriggers {
    1: optional list<string> paths
    2: optional list<string> labels
    3: optional list<string> events
}

// BotExecution 执行画像投影。
struct BotExecution {
    1: optional i32 timeout_seconds
    2: optional string sandbox
    3: optional i32 max_review_n
}

// ReviewBot Bot 投影（状态/current_version/dirty 由服务端维护）。
struct ReviewBot {
    1: required string id
    2: required string slug
    3: required string name
    4: optional string description
    5: required string status
    6: required string role
    7: required string harness
    8: required string execution_mode
    9: required string gate_mode
    10: optional string instructions
    11: optional list<string> skill_refs
    12: optional BotTriggers triggers
    13: optional BotExecution execution
    14: optional string model
    15: required i32 current_version
    16: required bool dirty
    17: optional string schema_version
    18: optional string created_by
    19: optional string updated_by
    20: optional i64 created_at
    21: optional i64 updated_at
}

// ReviewBotVersion 不可变发布快照投影。
struct ReviewBotVersion {
    1: required i32 version
    2: optional string note
    3: optional string config_json
    4: optional string created_by
    5: optional i64 created_at
}

// BotTemplate 内置模板投影（不含 harness——部署相关，克隆时选择）。
struct BotTemplate {
    1: required string key
    2: required string name
    3: optional string description
    4: required string role
    5: required string gate_mode
    6: optional string instructions
    7: optional list<string> skill_refs
    8: optional BotTriggers triggers
}

struct CreateReviewBotResponse {
    1: required ReviewBot bot
}

struct UpdateReviewBotResponse {
    1: required ReviewBot bot
}

struct GetReviewBotResponse {
    1: required ReviewBot bot
}

struct ListReviewBotsRequest {
    1: optional string status (api.query="status")
    2: optional string role (api.query="role")
    3: optional string harness (api.query="harness")
    4: optional string query (api.query="q")
    5: optional i32 limit (api.query="limit")
    6: optional i32 offset (api.query="offset")
}

struct ListReviewBotsResponse {
    1: list<ReviewBot> bots
    2: i64 total
}

struct DeleteReviewBotResponse {
    1: bool deleted
}

struct PublishReviewBotResponse {
    1: required ReviewBot bot
    2: required ReviewBotVersion version
}

struct RollbackReviewBotResponse {
    1: required ReviewBot bot
    2: required ReviewBotVersion version
}

struct ListReviewBotVersionsResponse {
    1: list<ReviewBotVersion> versions
    2: i64 total
}

struct CloneReviewBotResponse {
    1: required ReviewBot bot
}

struct ExportReviewBotResponse {
    1: required string config_json
    2: required i32 current_version
    3: optional i64 exported_at
}

struct ImportReviewBotResponse {
    1: required ReviewBot bot
}

struct ListBotTemplatesResponse {
    1: list<BotTemplate> templates
}

// ReviewBotBinding Bot ↔ 仓库绑定投影（V12-b）。
struct ReviewBotBinding {
    1: required string id
    2: required string bot_id
    3: required string platform
    4: required string owner
    5: required string repo
    6: required bool enabled
    7: required i32 priority
    8: optional i64 created_at
}

struct BindReviewBotResponse {
    1: required ReviewBotBinding binding
}

struct DeleteReviewBotBindingResponse {
    1: bool deleted
}

struct ListReviewBotBindingsResponse {
    1: list<ReviewBotBinding> bindings
}

// DryRunReviewBotResponse V12-c Bot 试跑：异步 dry-run 任务（零平台副作用），
// 客户端用既有 GET /tasks/:taskId 轮询结果。
struct DryRunReviewBotResponse {
    1: required string task_id
    2: required string status
    3: bool dry_run
}