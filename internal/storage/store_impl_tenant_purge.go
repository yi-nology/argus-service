// store_impl_tenant_purge.go —— PurgeTenant 的包级实现（#109a 租户级级联清理）。
//
// 退订/法务留存的兑现面：给定租户 ID，把其在**全部租户业务表**中的行物理删除
//（软删 grace 不适用——退订 = 立即清除，没有恢复窗口）。零外键的全库形态下
// 级联只能逐表清（审计票 #109 的现状列），本工具把「逐表手写」收敛为单一入口
// + 表清单与 tenantBackfillTables 同源（加列即自动纳入清理面）。
//
// 谓词口径：Table 裸表形态 + 显式 tenant.WithoutScope(ctx)。gormx v0.22 起
// 租户回调对无 schema/裸 Table 语句 fail-closed（ErrNoTenant），必须显式声明
// 逃生门；本函数自己拼 tenant_id 条件，且刻意连同软删行一起物理清除（退约语义）。
//
// 事务形态：逐表单 DELETE（不跨表事务）——退约清理是低频运维操作，单表语句
// 失败留已清表计数供人工续跑；跨表大事务反而长锁写通道（SQLite 队头阻塞）。

package storage

import (
	"context"
	"fmt"

	"github.com/yi-nology/argus/internal/tenant"
)

// purgeTargets 租户业务表清单（裸表名，逐条单 DELETE）。
// 与 tenantBackfillTables 同源（回填⊆清理，历史表全可清）——加表漏清由
// TestPurgeTargetsCoverTenantScopedTables 对 autoMigrateModels 全集核对
// （P2-3⑤：原两清单互查在新表两边都不登记时空转，V12/V13 三族连同
// rpolicy 三表正是这样漏的）；刻意不清理的表在 purgeExcluded 随理由。
var purgeTargets = []string{
	"tasks", "finding_prints", "pattern_signals", "review_targets",
	"print_aliases", "repo_settings", "qa_sessions", "usage_events",
	"budget_reservations", "event_outbox", "comment_deliveries",
	"fp_case_buckets", "side_effect_release_audits",
	"side_effects", "side_effect_fences",
	// v9.7.0 平台账户改实例级：platform_accounts 不随租户退订删除（canonical
	// 行 default + 历史行保留回滚）；租户平台开关随租户清理。
	"tenant_platform_overrides",
	// P2-3⑤ 补漏：租户业务表后来者居上忘登记（系统性）——
	// V12 ReviewBot / V13 Workflow / HarnessProfile 三族 + #16 rpolicy 三表。
	"review_bots", "review_bot_versions", "review_bot_bindings",
	"review_workflows", "review_workflow_versions", "review_workflow_bindings",
	"harness_profiles", "harness_profile_versions",
	"review_policies", "review_policy_versions", "review_policy_bindings",
	// 租户数据面：仓登记 / 合并操作 / 修复审批票 / webhook 订阅与投递档案。
	// V14-a 执行租约（runtime 态随任务清理）。
	"exec_leases",
	// V14-d 持久化执行事件（随任务清理；#348）。
	"exec_events",
	"tenant_repos", "merge_operations", "fix_approval_tickets",
	"webhook_subscriptions", "webhook_out_deliveries", "webhook_inbound_payloads",
	// V15 误报反馈账本（#350）。
	"finding_feedbacks",
}

// purgeExcluded 带 tenant_id 列但刻意不入清理面的表（理由随行——豁免必须
// 显式，死条目/缺理由由 TestPurgeTargetsCoverTenantScopedTables 拦截）。
var purgeExcluded = map[string]string{
	// v9.7.0 实例级：canonical default 行 + 历史行保留回滚（清单注释在案）。
	"platform_accounts": "实例级账户（canonical default + 历史行保留回滚），不随租户删",
	// 身份面：删用户破坏审计归因（created_by 指向）与登录态；退订租户的
	// 用户处置是产品决策（禁用/保留待拍板），清理工具不越权代拍。
	"users":    "身份面：审计归因与登录态依赖，用户处置待产品拍板",
	"invites":  "身份面（同 users）",
	"sessions": "身份面（同 users；过期由自身生命周期清理）",
	// 审计留存：purge 文件头「退订/法务留存的兑现面」——法务要留的恰是审计。
	"control_plane_audits": "审计留存（法务面）：退订不删审计",
}

// purgeTenant 的包级实现（转发壳见原文件）。
func purgeTenant(s *Store, ctx context.Context, tenantID string, dryRun bool) (map[string]int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// 跨租户运维逃生门：本函数显式拼 tenant_id 谓词，无需回调再注入。
	ctx = tenant.WithoutScope(ctx)
	out := map[string]int64{}
	err := s.withWrite(func() error {
		for _, table := range purgeTargets {
			if dryRun {
				var n int64
				if err := s.db.WithContext(ctx).Table(table).
					Where("tenant_id = ?", tenantID).Count(&n).Error; err != nil {
					return fmt.Errorf("purge dry-run %s: %w", table, err)
				}
				if n > 0 {
					out[table] = n
				}
				continue
			}
			res := s.db.WithContext(ctx).Table(table).
				Where("tenant_id = ?", tenantID).Delete(nil)
			if res.Error != nil {
				return fmt.Errorf("purge %s: %w", table, res.Error)
			}
			if res.RowsAffected > 0 {
				out[table] = res.RowsAffected
			}
		}
		return nil
	})
	return out, err
}
