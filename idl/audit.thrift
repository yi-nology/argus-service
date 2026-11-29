// audit.thrift —— G11 控制面审计查询面：GET /audit 按动作/时间过滤回看
// 持久化审计行（storage.ControlPlaneAudit）。类型本域定义；service 声明在
// master idl/argus.thrift（AuditService 块，新 service 块全量生成）。
namespace go argus

// ControlPlaneAuditEntry 一条持久化审计行。
struct ControlPlaneAuditEntry {
    1: i64 id
    2: string action              // 审计动作名（task.cancel / auth.login / …）
    3: string detail              // 结构化字段 JSON（task_id 等在内）
    4: string operator_fp         // 操作员 token 指纹（sha256 前 8 字节 hex）
    5: string tenant              // 租户归属
    6: i64 created_at             // Unix 秒
}

// ListAuditsRequest 审计查询过滤（created_at 倒序）。
struct ListAuditsRequest {
    1: optional string action     // 空 = 全部动作
    2: optional i64 since         // Unix 秒下界（含）
    3: optional i64 until         // Unix 秒上界（含）
    4: optional i32 limit         // 缺省 50，上限 200
}

struct ListAuditsResponse {
    1: list<ControlPlaneAuditEntry> entries
}
