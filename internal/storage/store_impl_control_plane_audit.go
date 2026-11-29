// store_impl_control_plane_audit.go —— G11 控制面审计的包级实现
// （转发壳见 control_plane_audit.go）。
package storage

import (
	"context"
	"time"

	"github.com/yi-nology/argus/internal/tenant"
)

// recordControlPlaneAudit 的包级实现。tenant 归属由 ctx 提取（nil 回落 default）。
func recordControlPlaneAudit(s *Store, ctx context.Context, action, detail, operatorFP string) error {
	row := ControlPlaneAudit{
		TenantID:   tenant.FromContext(ctx),
		Action:     action,
		Detail:     detail,
		OperatorFP: operatorFP,
		CreatedAt:  time.Now(),
	}
	return s.db.WithContext(ctx).Create(&row).Error
}

// listControlPlaneAudits 的包级实现。
func listControlPlaneAudits(s *Store, ctx context.Context, f ControlPlaneAuditFilter) ([]ControlPlaneAudit, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	q := s.db.WithContext(ctx).Model(&ControlPlaneAudit{})
	if f.Action != "" {
		q = q.Where("action = ?", f.Action)
	}
	if !f.Since.IsZero() {
		q = q.Where("created_at >= ?", f.Since)
	}
	if !f.Until.IsZero() {
		q = q.Where("created_at <= ?", f.Until)
	}
	var rows []ControlPlaneAudit
	err := q.Order("created_at DESC").Limit(limit).Find(&rows).Error
	return rows, err
}
