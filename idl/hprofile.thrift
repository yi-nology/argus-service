// hprofile.thrift —— HarnessProfile 注册面（V13.3）：执行画像/版本投影。
// 配置体（create/update）走原始 JSON + 服务层 hprofile.ParseConfig 严格校验
// （与 /bots、/workflows 同范式），不在 IDL 里重复定义 DSL 结构。
// service 声明在 master idl/argus.thrift。
namespace go argus

// HarnessProfile 执行画像投影（状态/current_version/dirty 由服务端维护）。
struct HarnessProfile {
    1: required string id
    2: required string slug
    3: required string name
    4: optional string description
    5: required string status
    6: required string schema_version
    7: required i32 current_version
    8: required bool dirty
    9: required string harness
    10: optional string execution_json
    11: optional string model
    12: optional string created_by
    13: optional string updated_by
    14: optional i64 created_at
    15: optional i64 updated_at
}

// HarnessProfileVersion 发布快照投影。
struct HarnessProfileVersion {
    1: required string id
    2: required string profile_id
    3: required i32 version
    4: optional string note
    5: optional string config_json
    6: optional string created_by
    7: optional i64 created_at
}

struct CreateHarnessProfileResponse {
    1: required HarnessProfile profile
}

struct UpdateHarnessProfileResponse {
    1: required HarnessProfile profile
}

struct GetHarnessProfileResponse {
    1: required HarnessProfile profile
}

struct ListHarnessProfilesRequest {
    1: optional string status (api.query="status")
    2: optional string harness (api.query="harness")
    3: optional string query (api.query="query")
    4: optional i32 limit (api.query="limit")
    5: optional i32 offset (api.query="offset")
}

struct ListHarnessProfilesResponse {
    1: required list<HarnessProfile> profiles
    2: required i64 total
}

struct DeleteHarnessProfileResponse {
    1: required bool deleted
}

struct PublishHarnessProfileResponse {
    1: required HarnessProfile profile
    2: required HarnessProfileVersion version
}

struct RollbackHarnessProfileResponse {
    1: required HarnessProfile profile
    2: required HarnessProfileVersion version
}

struct ListHarnessProfileVersionsRequest {
    1: required string profileId (api.path="profileId")
    2: optional i32 limit (api.query="limit")
    3: optional i32 offset (api.query="offset")
}

struct ListHarnessProfileVersionsResponse {
    1: required list<HarnessProfileVersion> versions
    2: required i64 total
}
