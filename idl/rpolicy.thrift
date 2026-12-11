// rpolicy.thrift —— ReviewPolicy 注册面（#16 后半 / V13.4 批次 2）：审查策略
// 版本化/绑定投影。配置体（create/update）走原始 JSON + 服务层
// rpolicy.ParseConfig 严格校验（与 /bots、/workflows、/harness-profiles 同范式），
// 不在 IDL 里重复定义 DSL 结构。
// service 声明在 master idl/argus.thrift。
namespace go argus

// ReviewPolicy 审查策略投影（状态/current_version/dirty 由服务端维护）。
struct ReviewPolicy {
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

// ReviewPolicyVersion 发布快照投影。
struct ReviewPolicyVersion {
    1: required string id
    2: required string policy_id
    3: required i32 version
    4: optional string note
    5: optional string config_json
    6: optional string created_by
    7: optional i64 created_at
}

// ReviewPolicyBinding 仓库坐标绑定投影。
struct ReviewPolicyBinding {
    1: required string id
    2: required string policy_id
    3: required string platform
    4: required string owner
    5: required string repo
    6: optional string created_by
    7: optional i64 created_at
}

struct CreateReviewPolicyResponse {
    1: required ReviewPolicy policy
}

struct GetReviewPolicyResponse {
    1: required ReviewPolicy policy
}

struct UpdateReviewPolicyResponse {
    1: required ReviewPolicy policy
}

struct DeleteReviewPolicyResponse {
    1: required bool deleted
}

struct ListReviewPoliciesRequest {
    1: optional string status (api.query="status"),
    2: optional string query (api.query="query"),
    3: optional i32 limit (api.query="limit"),
    4: optional i32 offset (api.query="offset")
}

struct ListReviewPoliciesResponse {
    1: required list<ReviewPolicy> items
    2: required i64 total
}

struct PublishReviewPolicyResponse {
    1: required ReviewPolicy policy
    2: required ReviewPolicyVersion version
}

struct RollbackReviewPolicyResponse {
    1: required ReviewPolicy policy
    2: required ReviewPolicyVersion version
}

struct ListReviewPolicyVersionsResponse {
    1: required list<ReviewPolicyVersion> items
    2: required i64 total
}

struct DeleteReviewPolicyBindingResponse {
    1: required bool deleted
}

struct UpsertReviewPolicyBindingRequest {
    1: required string platform
    2: required string owner
    3: required string repo
    4: optional string policy_id (api.body="policy_id")
}

struct UpsertReviewPolicyBindingResponse {
    1: required ReviewPolicyBinding binding
}

struct GetReviewPolicyBindingResponse {
    1: optional ReviewPolicyBinding binding
}

struct ListReviewPolicyBindingsResponse {
    1: required list<ReviewPolicyBinding> items
    2: required i64 total
}
