// service_audit_tenant.go —— 审计租户字段注入（#103）+ G11 持久化旁路。
//
// oagentkit/obs/audit 的 Log(action, fields...) 无 ctx 形参——租户归属从
// 调用点 ctx 提取后注入 kv 对，统一走本 helper（全部审计调用点同口径，防漏注）。
// nil Audit/空 ctx 安全（tenant.FromContext 归一 default）。
//
// G11：结构化日志之外再落 control_plane_audits 行（best-effort——写失败只留
// 日志不阻断业务；查询面 GET /audit）。
package service

import (
	"context"
	"encoding/json"

	"github.com/oagentkit/obs/audit"

	"github.com/yi-nology/argus/internal/tenant"
)

// audit 租户感知审计：ctx 租户 + 自然人操作员/角色 + 客户端 IP/UA + token 指纹自动并入
// （已有同名字段后者不覆盖——调用方显式值优先）。日志面 + 持久化面同口径。
func (s *Service) audit(ctx context.Context, action audit.Action, fields ...any) {
	fields = append(fields, "tenant", tenant.FromContext(ctx))
	fp := TokenFPFromContext(ctx)
	if fp != "" {
		fields = append(fields, "operator_fp", fp)
	}
	if user, role, ok := SessionFromContext(ctx); ok && user != "" {
		fields = append(fields, "operator", user, "operator_role", role)
	} else if fp != "" {
		fields = append(fields, "operator", "(static-token)")
	}
	if meta := ClientMetaFromContext(ctx); meta.IP != "" || meta.UserAgent != "" {
		if meta.IP != "" {
			fields = append(fields, "client_ip", meta.IP)
		}
		if meta.UserAgent != "" {
			ua := meta.UserAgent
			if len(ua) > 160 {
				ua = ua[:160]
			}
			fields = append(fields, "user_agent", ua)
		}
	}
	if s.Audit != nil {
		s.Audit.Log(action, fields...)
	}
	// G11 持久化（旁路）：kv 数组转 JSON 对象落行；失败只 Warn 不阻断业务。
	if s.Store == nil {
		return
	}
	kv := make(map[string]any, len(fields)/2+1)
	for i := 0; i+1 < len(fields); i += 2 {
		if k, ok := fields[i].(string); ok {
			// first-wins：调用方显式字段优先（与日志面「后者不覆盖」同口径）。
			if _, exists := kv[k]; !exists {
				kv[k] = fields[i+1]
			}
		}
	}
	detail, err := json.Marshal(kv)
	if err != nil {
		s.log().Warn("argus.audit.persist_marshal_failed", "action", string(action), "error", err.Error())
		return
	}
	if err := s.Store.RecordControlPlaneAudit(ctx, string(action), string(detail), fp); err != nil {
		s.log().Warn("argus.audit.persist_failed", "action", string(action), "error", err.Error())
	}
}
