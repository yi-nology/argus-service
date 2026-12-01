// plugin_overrides_test.go —— 插件覆盖层 upsert 幂等 + 回读（v9.4.0 /agents 能力开关）。
package storage

import (
	"context"
	"testing"
)

func TestPluginOverridesUpsertRoundtrip(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	if err := s.UpsertPluginOverride(ctx, "security", false, "tester", "止损临时关"); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, err := s.GetPluginOverrides(ctx)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if v, ok := got["security"]; !ok || v {
		t.Fatalf("期望 security=false 覆盖行，got %v", got)
	}

	// 二次 upsert 改值 + 审计字段随行更新（幂等覆盖，不产生第二行）
	if err := s.UpsertPluginOverride(ctx, "security", true, "tester2", "恢复启用"); err != nil {
		t.Fatalf("upsert2: %v", err)
	}
	if got, err = s.GetPluginOverrides(ctx); err != nil {
		t.Fatalf("get2: %v", err)
	}
	if !got["security"] {
		t.Fatalf("期望 security=true，got %v", got)
	}

	// 恒一行：覆盖层是状态不是流水
	var n int64
	if err := s.db.WithContext(ctx).Model(&PluginOverride{}).Count(&n).Error; err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Fatalf("期望 1 行覆盖记录，got %d", n)
	}
}
