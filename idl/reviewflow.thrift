// reviewflow.thrift —— Review Workflow 注册面（V13-a）：工作流/版本/绑定/模板投影。
// 配置体（create/update/import）走原始 JSON + 服务层 reviewflow.ParseConfig
// 严格校验（与 /bots 同范式），不在 IDL 里重复定义 DSL 结构。
// service 声明在 master idl/argus.thrift。
namespace go argus

// ReviewWorkflow 工作流投影（状态/current_version/dirty 由服务端维护）。
struct ReviewWorkflow {
    1: required string id
    2: required string slug
    3: required string name
    4: optional string description
    5: required string status
    6: required string schema_version
    7: required i32 current_version
    8: required bool dirty
    9: optional string config_json
    10: optional string created_by
    11: optional string updated_by
    12: optional i64 created_at
    13: optional i64 updated_at
}

// ReviewWorkflowVersion 发布快照投影。
struct ReviewWorkflowVersion {
    1: required string id
    2: required string workflow_id
    3: required i32 version
    4: optional string note
    5: optional string config_json
    6: optional string created_by
    7: optional i64 created_at
}

// ReviewWorkflowBinding 仓库绑定投影。
struct ReviewWorkflowBinding {
    1: required string id
    2: required string workflow_id
    3: required string platform
    4: required string owner
    5: required string repo
    6: required bool enabled
    7: required i32 priority
    8: optional string created_by
    9: optional i64 created_at
}

// ReviewWorkflowTemplate 内置模板投影（config_json 为可直接导入的 schema v1）。
struct ReviewWorkflowTemplate {
    1: required string slug
    2: required string name
    3: required string description
    4: required string config_json
}

struct CreateReviewWorkflowResponse {
    1: required ReviewWorkflow workflow
}

struct UpdateReviewWorkflowResponse {
    1: required ReviewWorkflow workflow
}

struct GetReviewWorkflowResponse {
    1: required ReviewWorkflow workflow
}

struct ListReviewWorkflowsRequest {
    1: optional string status (api.query="status")
    2: optional string query (api.query="query")
    3: optional i32 limit (api.query="limit")
    4: optional i32 offset (api.query="offset")
}

struct ListReviewWorkflowsResponse {
    1: required list<ReviewWorkflow> workflows
    2: required i64 total
}

struct DeleteReviewWorkflowResponse {
    1: required bool deleted
}

struct PublishReviewWorkflowResponse {
    1: required ReviewWorkflow workflow
    2: required ReviewWorkflowVersion version
}

struct RollbackReviewWorkflowResponse {
    1: required ReviewWorkflow workflow
    2: required ReviewWorkflowVersion version
}

struct CloneReviewWorkflowResponse {
    1: required ReviewWorkflow workflow
}

struct ExportReviewWorkflowResponse {
    1: required string config_json
    2: required i32 current_version
    3: optional i64 exported_at
}

struct ImportReviewWorkflowResponse {
    1: required ReviewWorkflow workflow
}

struct ListReviewWorkflowTemplatesResponse {
    1: required list<ReviewWorkflowTemplate> templates
}

struct ListReviewWorkflowVersionsResponse {
    1: required list<ReviewWorkflowVersion> versions
    2: required i64 total
}

struct BindReviewWorkflowResponse {
    1: required ReviewWorkflowBinding binding
}

struct DeleteReviewWorkflowBindingResponse {
    1: required bool deleted
}

struct ListReviewWorkflowBindingsResponse {
    1: required list<ReviewWorkflowBinding> bindings
}

// DryRunReviewWorkflowResponse V13-b Workflow 试跑：异步 dry-run 任务
// （零平台副作用），客户端用既有 GET /tasks/:taskId 轮询结果。
struct DryRunReviewWorkflowResponse {
    1: required string task_id
    2: required string status
    3: bool dry_run
}