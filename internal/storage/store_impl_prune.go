// store_impl_prune.go —— Store 方法体的包级实现（转发壳见原文件）。

package storage

import (
	"context"
	"time"

	"github.com/yi-nology/argus/internal/tenant"
)

// pruneTasks 的包级实现（转发壳见原文件）。
// #109a 软删除第一阶：retention 到期的终态任务**置 deleted_at**（不再硬删），
// 同时清 event_id——软删行继续占 idx_tasks_event_id 会让同 delivery 重投递被
// 误判幂等去重（NULL 不占唯一键，重投递可正常重建任务）。grace 窗口后的
// 第二阶硬删见 pruneTasksHard。
// 保留期清理是全局卫生操作：显式 WithoutScope（租户谓词只给 default 会把
// 其他租户的任务憋到永不清理——与 #109c outbox 同款潜伏缺陷，本次一并根治）。
func pruneTasks(s *Store, ctx context.Context, cutoff time.Time) (total int64, err error) {
	ctx = tenant.WithoutScope(ctx)
	now := time.Now()
	err = s.withWrite(func() error {
		for {
			var batch []string
			// 必须显式过滤 deleted_at IS NULL：WithoutScope 绕过了软删作用域回调，
			// 漏加该条件会在超龄行 >= 500 时无限重复选出同一批已软删行导致启动死循环。
			if err := s.db.WithContext(ctx).Model(&Task{}).
				Where("deleted_at IS NULL AND status IN ? AND created_at < ?",
					[]string{StatusDone, StatusFailed, StatusStale}, cutoff).
				Limit(500).Pluck("id", &batch).Error; err != nil {
				return err
			}
			if len(batch) == 0 {
				return nil
			}
			res := s.db.WithContext(ctx).Model(&Task{}).
				Where("id IN ? AND deleted_at IS NULL", batch).
				UpdateColumns(map[string]any{"deleted_at": now, "event_id": nil})
			if res.Error != nil {
				return res.Error
			}
			total += res.RowsAffected
			if res.RowsAffected == 0 || len(batch) < 500 {
				return nil
			}
		}
	})
	return total, err
}

// pruneTasksHard 的包级实现（转发壳见原文件）。
// #109a 第二阶：软删 grace 窗口（软删时刻 < graceCutoff）的行**物理删除**。
// 需要看见软删行 → 显式 tenant.WithDeleted + WithoutScope（双逃生门，注释即
// 理由：保留期清理全局卫生）。 grace 由调用方给定（retention + 宽限）。
func pruneTasksHard(s *Store, ctx context.Context, graceCutoff time.Time) (total int64, err error) {
	ctx = tenant.WithDeleted(tenant.WithoutScope(ctx))
	err = s.withWrite(func() error {
		for {
			var batch []string
			if err := s.db.WithContext(ctx).Model(&Task{}).
				Where("deleted_at IS NOT NULL AND deleted_at < ?", graceCutoff).
				Limit(500).Pluck("id", &batch).Error; err != nil {
				return err
			}
			if len(batch) == 0 {
				return nil
			}
			res := s.db.WithContext(ctx).Where("id IN ?", batch).Delete(&Task{})
			total += res.RowsAffected
			if res.Error != nil {
				return res.Error
			}
			if len(batch) < 500 {
				return nil
			}
		}
	})
	return total, err
}

// pruneQASessions 的包级实现（转发壳见原文件）。
// 保留期清理是全局卫生操作：显式 WithoutScope（租户谓词只给 default 会把
// 其他租户的会话憋到永不清理）。删除条件仍带 updated_at < cutoff——同
// session_key 在不同租户各有一行，不能误删其他租户的新鲜会话。
func pruneQASessions(s *Store, ctx context.Context, cutoff time.Time) (total int64, err error) {
	ctx = tenant.WithoutScope(ctx)
	err = s.withWrite(func() error {
		for {
			var batch []string
			if err := s.db.WithContext(ctx).Model(&QASession{}).
				Where("updated_at < ?", cutoff).Limit(500).Pluck("session_key", &batch).Error; err != nil {
				return err
			}
			if len(batch) == 0 {
				return nil
			}
			res := s.db.WithContext(ctx).Where("session_key IN ? AND updated_at < ?", batch, cutoff).Delete(&QASession{})
			total += res.RowsAffected
			if res.Error != nil {
				return res.Error
			}
			if len(batch) < 500 {
				return nil
			}
		}
	})
	return total, err
}

// pruneStalePrints 的包级实现（转发壳见原文件）。
// 保留期清理是全局卫生操作：显式 WithoutScope（非 default 租户同样清理）。
// 必须按主键 id 选批/删除：print 是 file+line+comment 内容指纹，唯一索引含
// PR number，同一指纹可在多个 PR/租户存在——按 print 值批删会误删其他 PR 的
// 新鲜条目；别名按原行的租户+PR+指纹精确清理。
func pruneStalePrints(s *Store, ctx context.Context, cutoff time.Time) (total int64, err error) {
	ctx = tenant.WithoutScope(ctx)
	err = s.withWrite(func() error {
		type stalePrint struct {
			ID       uint   `gorm:"column:id"`
			TenantID string `gorm:"column:tenant_id"`
			Platform string `gorm:"column:platform"`
			Owner    string `gorm:"column:owner"`
			Repo     string `gorm:"column:repo"`
			Number   string `gorm:"column:number"`
			Print    string `gorm:"column:print"`
		}
		for {
			var batch []stalePrint
			if err := s.db.WithContext(ctx).Model(&FindingPrint{}).
				Select("id, tenant_id, platform, owner, repo, number, print").
				Where("last_seen_at < ?", cutoff).Limit(500).Find(&batch).Error; err != nil {
				return err
			}
			if len(batch) == 0 {
				return nil
			}
			ids := make([]uint, 0, len(batch))
			for _, row := range batch {
				ids = append(ids, row.ID)
			}
			res := s.db.WithContext(ctx).Where("id IN ?", ids).Delete(&FindingPrint{})
			total += res.RowsAffected
			if res.Error != nil {
				return res.Error
			}
			for _, row := range batch {
				if err := s.db.WithContext(ctx).
					Where("tenant_id = ? AND platform = ? AND owner = ? AND repo = ? AND number = ? AND print_fp = ?",
						row.TenantID, row.Platform, row.Owner, row.Repo, row.Number, row.Print).
					Delete(&PrintAlias{}).Error; err != nil {
					return err
				}
			}
			if len(batch) < 500 {
				return nil
			}
		}
	})
	return total, err
}

// repoMonthlyTokens 的包级实现（转发壳见原文件）。
func repoMonthlyTokens(s *Store, ctx context.Context, platform, owner, repo string, since time.Time) (int64, error) {
	var agg struct {
		Total int64 `gorm:"column:total"`
	}
	// 必须用 Find（Query 回调）而非 Scan（Row 回调）：Scan 绕过租户/软删谓词，
	// 会读到跨租户同坐标仓库或已软删任务的用量。
	err := s.quietDB().WithContext(ctx).Model(&Task{}).
		Where("platform = ? AND owner = ? AND repo = ? AND status = ? AND created_at >= ?",
			platform, owner, repo, StatusDone, since).
		Select("COALESCE(SUM(tokens_used),0) AS total").Find(&agg).Error
	return agg.Total, err
}

// monthlyTokensByRepo 的包级实现（转发壳见原文件）。
func monthlyTokensByRepo(s *Store, ctx context.Context, since time.Time) ([]RepoTokenUsage, error) {
	var out []RepoTokenUsage
	err := s.quietDB().WithContext(ctx).Model(&Task{}).
		Select("platform, owner, repo, SUM(tokens_used) AS tokens, COUNT(*) AS tasks").
		Where("status = ? AND created_at >= ?", StatusDone, since).
		Group("platform, owner, repo").Order("tokens DESC").Find(&out).Error
	return out, err
}

// repoMonthlyTokensReal 的包级实现（转发壳见原文件）。
func repoMonthlyTokensReal(s *Store, ctx context.Context, platform, owner, repo string, since time.Time) (int64, error) {
	var agg struct {
		Total int64 `gorm:"column:total"`
	}
	// 同 repoMonthlyTokens：Find 走 Query 回调以注入租户谓词（Scan 会跨租户串账）。
	err := s.quietDB().WithContext(ctx).Model(&UsageEvent{}).
		Where("platform = ? AND owner = ? AND repo = ? AND status = ? AND occurred_at >= ?",
			platform, owner, repo, UsageSettled, since).
		Select("COALESCE(SUM(input_tokens + output_tokens),0) AS total").Find(&agg).Error
	return agg.Total, err
}

// monthlyTokensByRepoReal 的包级实现（转发壳见原文件）。
func monthlyTokensByRepoReal(s *Store, ctx context.Context, since time.Time) ([]RepoTokenUsage, error) {
	var out []RepoTokenUsage
	err := s.quietDB().WithContext(ctx).Model(&UsageEvent{}).
		Select("platform, owner, repo, SUM(input_tokens + output_tokens) AS tokens, "+
			"COUNT(DISTINCT task_id) AS tasks").
		Where("status = ? AND occurred_at >= ?", UsageSettled, since).
		Group("platform, owner, repo").Order("tokens DESC").Find(&out).Error
	return out, err
}

// pruneUsageEvents 的包级实现（转发壳见原文件）。
func pruneUsageEvents(s *Store, ctx context.Context, cutoff time.Time) (total int64, err error) {
	// 保留期清理是全局卫生操作：显式 WithoutScope（非 default 租户同样清理）。
	ctx = tenant.WithoutScope(ctx)
	err = s.withWrite(func() error {
		for {
			var ids []uint
			if err := s.db.WithContext(ctx).Model(&UsageEvent{}).
				Where("occurred_at < ?", cutoff).Limit(500).Pluck("id", &ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				break
			}
			res := s.db.WithContext(ctx).Where("id IN ?", ids).Delete(&UsageEvent{})
			total += res.RowsAffected
			if res.Error != nil {
				return res.Error
			}
			if len(ids) < 500 {
				break
			}
		}
		for {
			var ids []uint
			if err := s.db.WithContext(ctx).Model(&BudgetReservation{}).
				Where("status <> ? AND updated_at < ?", ReservationReserved, cutoff).
				Limit(500).Pluck("id", &ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				break
			}
			res := s.db.WithContext(ctx).Where("id IN ?", ids).Delete(&BudgetReservation{})
			total += res.RowsAffected
			if res.Error != nil {
				return res.Error
			}
			if len(ids) < 500 {
				break
			}
		}
		return nil
	})
	return total, err
}

// statsOverview 的包级实现（转发壳见原文件）。
func statsOverview(s *Store, ctx context.Context, since time.Time, platform, owner, repo string) ([]RepoStats, error) {
	var aggs []struct {
		Platform       string
		Owner          string
		Repo           string
		TasksDone      int64
		Approved       int64
		Commented      int64
		Rejected       int64
		Tokens         int64
		ReplyThrottled int64
		SilencedFloor  int64
		SilencedCap    int64
	}
	tq := s.quietDB().WithContext(ctx).Model(&Task{}).
		Select("platform, owner, repo, COUNT(*) AS tasks_done, "+
			"COALESCE(SUM(CASE WHEN verdict = 'approve' THEN 1 ELSE 0 END),0) AS approved, "+
			"COALESCE(SUM(CASE WHEN verdict = 'comment' THEN 1 ELSE 0 END),0) AS commented, "+
			"COALESCE(SUM(CASE WHEN verdict = 'request_changes' THEN 1 ELSE 0 END),0) AS rejected, "+
			"COALESCE(SUM(tokens_used),0) AS tokens, "+
			"COALESCE(SUM(CASE WHEN reply_state = 'throttled' THEN 1 ELSE 0 END),0) AS reply_throttled, "+
			"COALESCE(SUM(silenced_floor),0) AS silenced_floor, "+
			"COALESCE(SUM(silenced_cap),0) AS silenced_cap").
		Where("status = ? AND created_at >= ?", StatusDone, since).
		Group("platform, owner, repo")
	if platform != "" {
		tq = tq.Where("platform = ?", platform)
	}
	if owner != "" {
		tq = tq.Where("owner = ?", owner)
	}
	if repo != "" {
		tq = tq.Where("repo = ?", repo)
	}
	if err := tq.Order("tasks_done DESC").Find(&aggs).Error; err != nil {
		return nil, err
	}

	var sups []struct {
		Platform string
		Owner    string
		Repo     string
		N        int64
	}
	sq := s.quietDB().WithContext(ctx).Model(&FindingPrint{}).
		Select("platform, owner, repo, COUNT(*) AS n").
		Where("status = ? AND first_seen_at >= ?", PrintSuppressed, since).
		Group("platform, owner, repo")
	if platform != "" {
		sq = sq.Where("platform = ?", platform)
	}
	if owner != "" {
		sq = sq.Where("owner = ?", owner)
	}
	if repo != "" {
		sq = sq.Where("repo = ?", repo)
	}
	if err := sq.Find(&sups).Error; err != nil {
		return nil, err
	}

	supMap := make(map[string]int64, len(sups))
	for _, x := range sups {
		supMap[x.Platform+"/"+x.Owner+"/"+x.Repo] = x.N
	}
	out := make([]RepoStats, 0, len(aggs))
	for _, a := range aggs {
		row := RepoStats{
			Platform: a.Platform, Owner: a.Owner, Repo: a.Repo,
			TasksDone: a.TasksDone, Approved: a.Approved,
			Commented: a.Commented, Rejected: a.Rejected, Tokens: a.Tokens,
			Suppressed:     supMap[a.Platform+"/"+a.Owner+"/"+a.Repo],
			ReplyThrottled: a.ReplyThrottled,
			SilencedFloor:  a.SilencedFloor,
			SilencedCap:    a.SilencedCap,
		}
		out = append(out, row)
	}
	return out, nil
}
