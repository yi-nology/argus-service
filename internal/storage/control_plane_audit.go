// control_plane_audit.go —— G11 控制面审计持久化的 Store 转发壳（模型与
// 包级实现在 store_impl_control_plane_audit.go）。
//
// 与 side_effect_release_audit 的分工：那张表是强释协议的**同事务**取证面
// （清租约则审计必在）；本表是全动作的**旁路面**（best-effort，写失败只留日志
// 不阻断业务）——审计缺失不该让业务操作失败。查询面 GET /audit。
package storage

import (
	"context"
	"time"
)

// ControlPlaneAudit 一条控制面审计行（只插入不更新；查询面按时间倒序）。
type ControlPlaneAudit struct {
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
	// TenantID 审计行租户归属（租户感知审计字段并入）。
	TenantID string `gorm:"column:tenant_id;size:64;not null;default:default;index"`
	// Action 审计动作名（audit.Action 词表：task.cancel / task.dry_run /
	// auth.login / fixpush.confirm / …）。
	Action string `gorm:"column:action;size:64;not null;index"`
	// Detail 结构化字段 JSON（fields 键值对序列化；task_id 等在内）。
	Detail string `gorm:"column:detail;type:text"`
	// OperatorFP 操作员 token 指纹（sha256 前 8 字节 hex；不落原 token）。
	OperatorFP string `gorm:"column:operator_fp;size:16"`
	// CreatedAt 审计时刻（查询面按时间过滤/倒序）。
	CreatedAt time.Time `gorm:"column:created_at;index"`
}

func (ControlPlaneAudit) TableName() string { return "control_plane_audits" }

// ControlPlaneAuditFilter 查询过滤（GET /audit 与 GET /console/audits）。
type ControlPlaneAuditFilter struct {
	Action    string    // 空 = 全部
	Keyword   string    // 可选模糊搜索（匹配 action / detail / operator_fp）
	Since     time.Time // 零值 = 不限
	Until     time.Time // 零值 = 不限
	BeforeID  int64     // 游标分页（id < BeforeID；<=0 不限）
	Limit     int       // 缺省 50，常规上限 200；ForExport 时上限 2000
	ForExport bool      // 合规导出场景放宽单批上限至 2000
}

// RecordControlPlaneAudit 落一行审计（best-effort 由调用方吞错）。
func (s *Store) RecordControlPlaneAudit(ctx context.Context, action, detail, operatorFP string) error {
	return recordControlPlaneAudit(s, ctx, action, detail, operatorFP)
}

// ListControlPlaneAudits 按过滤查询审计行（created_at 倒序，limit 钳 1-200）。
func (s *Store) ListControlPlaneAudits(ctx context.Context, f ControlPlaneAuditFilter) ([]ControlPlaneAudit, error) {
	return listControlPlaneAudits(s, ctx, f)
}
