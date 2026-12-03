// store_impl_control_plane_audit.go —— G11 控制面审计的包级实现
// （转发壳见 control_plane_audit.go）。
package storage

import (
	"context"
	"strings"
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

// listControlPlaneAudits 的包级实现：按 id DESC 确定性倒序，支持游标分页与关键字检索。
func listControlPlaneAudits(s *Store, ctx context.Context, f ControlPlaneAuditFilter) ([]ControlPlaneAudit, error) {
	maxLimit := 200
	if f.ForExport {
		maxLimit = 2000
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	q := s.db.WithContext(ctx).Model(&ControlPlaneAudit{})
	if f.Action != "" {
		q = q.Where("action = ?", f.Action)
	}
	if kw := strings.TrimSpace(f.Keyword); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("(action LIKE ? OR detail LIKE ? OR operator_fp LIKE ?)", like, like, like)
	}
	if !f.Since.IsZero() {
		q = q.Where("created_at >= ?", f.Since)
	}
	if !f.Until.IsZero() {
		q = q.Where("created_at <= ?", f.Until)
	}
	if f.BeforeID > 0 {
		q = q.Where("id < ?", f.BeforeID)
	}
	var rows []ControlPlaneAudit
	err := q.Order("id DESC").Limit(limit).Find(&rows).Error
	return rows, err
}
