// service_impl_audit.go —— G11 控制面审计查询面的包级实现（转发壳见
// service_controlplane.go）。拆出防超长文件阈值（400 行）。
package service

import (
	"context"
	"net/http"
	"time"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/storage"
)

// listAudits 的包级实现（G11）：admin / auditor / 部署超管可读本租户审计日志。
func listAudits(s *Service, ctx context.Context, req *argus.ListAuditsRequest) (*argus.ListAuditsResponse, int) {
	if !canReadAudit(ctx) {
		authzDeniedMetric(ctx, "/audit")
		return nil, http.StatusForbidden
	}
	f := storage.ControlPlaneAuditFilter{}
	if req != nil {
		f.Action = req.GetAction()
		if sec := req.GetSince(); sec > 0 {
			f.Since = time.Unix(sec, 0)
		}
		if sec := req.GetUntil(); sec > 0 {
			f.Until = time.Unix(sec, 0)
		}
		f.Limit = int(req.GetLimit())
	}
	rows, err := s.Store.ListControlPlaneAudits(ctx, f)
	if err != nil {
		return nil, http.StatusInternalServerError
	}
	entries := make([]*argus.ControlPlaneAuditEntry, 0, len(rows))
	for _, r := range rows {
		entries = append(entries, &argus.ControlPlaneAuditEntry{
			ID:         r.ID,
			Action:     r.Action,
			Detail:     r.Detail,
			OperatorFp: r.OperatorFP,
			Tenant:     r.TenantID,
			CreatedAt:  r.CreatedAt.Unix(),
		})
	}
	return &argus.ListAuditsResponse{Entries: entries}, http.StatusOK
}
