// store_impl_plugin_overrides.go —— 插件覆盖层方法体的包级实现（转发壳见 store.go）。
package storage

import (
	"context"
	"time"

	"gorm.io/gorm/clause"
)

// getPluginOverrides 的包级实现（转发壳见 store.go）。
func getPluginOverrides(s *Store, ctx context.Context) (map[string]bool, error) {
	rows := []PluginOverride{}
	if err := s.db.WithContext(ctx).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(rows))
	for _, r := range rows {
		out[r.PluginName] = r.Enabled
	}
	return out, nil
}

// upsertPluginOverride 的包级实现（转发壳见 store.go）。
func upsertPluginOverride(s *Store, ctx context.Context, name string, enabled bool, updatedBy, note string) error {
	row := PluginOverride{
		PluginName: name,
		Enabled:    enabled,
		Note:       note,
		UpdatedBy:  updatedBy,
		UpdatedAt:  time.Now(),
	}
	return s.withWrite(func() error {
		return s.db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "plugin_name"}},
			DoUpdates: clause.AssignmentColumns([]string{"enabled", "note", "updated_by", "updated_at"}),
		}).Create(&row).Error
	})
}
