// store_impl_cost_usage.go —— CostLedgerSnapshot 的包级实现。

package storage

import (
	"context"
	"time"
)

func costLedgerSnapshot(s *Store, ctx context.Context, since, until, now time.Time) (CostLedgerSnapshot, error) {
	var out CostLedgerSnapshot
	db := s.quietDB().WithContext(ctx)
	// 配额账：窗口内 done 任务（口径同 repoMonthlyTokens）。
	if err := db.Model(&Task{}).
		Select("id", "platform", "owner", "repo", "status", "tokens_used", "created_at", "artifacts_json", "result_json").
		Where("status = ? AND created_at >= ? AND created_at < ?", StatusDone, since, until).
		Find(&out.DoneTasks).Error; err != nil {
		return out, err
	}
	// 实销账：窗口内 settled 逐调用事件按任务聚合（口径同 monthlyTokensByRepoReal）。
	if err := db.Model(&UsageEvent{}).
		Select("task_id, platform, owner, repo, COALESCE(SUM(input_tokens + output_tokens),0) AS tokens, "+
			"COALESCE(SUM(estimated_cost),0) AS cost_usd, COUNT(*) AS calls").
		Where("status = ? AND occurred_at >= ? AND occurred_at < ?", UsageSettled, since, until).
		Group("task_id, platform, owner, repo").
		Order("tokens DESC").
		Find(&out.UsageByTask).Error; err != nil {
		return out, err
	}
	// 活跃预留：status=reserved 且租约未过期（口径同 monthlyReservedByRepo）。
	if err := db.Model(&BudgetReservation{}).
		Select("task_id, platform, owner, repo, COALESCE(SUM(tokens),0) AS tokens").
		Where("status = ? AND expires_at > ?", ReservationReserved, now).
		Group("task_id, platform, owner, repo").
		Find(&out.ReservedByTask).Error; err != nil {
		return out, err
	}
	// 归因所需任务行：三账触及的全部 task_id（含窗口外创建的在途任务）。
	idSet := map[string]struct{}{}
	for i := range out.DoneTasks {
		idSet[out.DoneTasks[i].ID] = struct{}{}
	}
	for i := range out.UsageByTask {
		idSet[out.UsageByTask[i].TaskID] = struct{}{}
	}
	for i := range out.ReservedByTask {
		idSet[out.ReservedByTask[i].TaskID] = struct{}{}
	}
	if len(idSet) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(idSet))
	for id := range idSet {
		if id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	if err := db.Model(&Task{}).
		Select("id", "platform", "owner", "repo", "status", "tokens_used", "created_at", "artifacts_json", "result_json").
		Where("id IN ?", ids).
		Find(&out.TaskAttrs).Error; err != nil {
		return out, err
	}
	return out, nil
}
