// store_cost_usage.go —— 成本与配额视图数据源（#354）：三账原始行聚合门面。
// 方法全部是转发壳，实现在 store_impl_cost_usage.go。
//
// 口径与既有月度用量面完全同源（不另造账）：
//   - 配额账 = done 任务 tokens_used（tasks.created_at 在窗口内，同 RepoMonthlyTokens）
//   - 实销账 = usage_events 逐调用实销（settled + occurred_at 在窗口内，同 RepoMonthlyTokensReal）
//   - 活跃预留 = budget_reservations reserved 且 expires_at > now（同 MonthlyReservedByRepo）
// service 层在原始行之上按冻结计划快照 / wf_step 成本归因做 Bot 与步骤维度归因。

package storage

import (
	"context"
	"time"
)

// TaskUsageAgg 按任务聚合的逐调用实销（真实消费账）。
type TaskUsageAgg struct {
	TaskID   string  `gorm:"column:task_id"`
	Platform string  `gorm:"column:platform"`
	Owner    string  `gorm:"column:owner"`
	Repo     string  `gorm:"column:repo"`
	Tokens   int64   `gorm:"column:tokens"`
	CostUSD  float64 `gorm:"column:cost_usd"`
	Calls    int64   `gorm:"column:calls"`
}

// TaskReservationAgg 按任务聚合的活跃预留（执行前已承诺、尚未花出）。
type TaskReservationAgg struct {
	TaskID   string `gorm:"column:task_id"`
	Platform string `gorm:"column:platform"`
	Owner    string `gorm:"column:owner"`
	Repo     string `gorm:"column:repo"`
	Tokens   int64  `gorm:"column:tokens"`
}

// CostLedgerSnapshot 成本与配额视图原始快照（租户谓词已由查询回调注入；
// service 层负责仓库行过滤与维度归因）。
type CostLedgerSnapshot struct {
	// DoneTasks 窗口内已完成任务（配额账来源；含归因所需 artifacts/result）。
	DoneTasks []Task
	// TaskAttrs 窗口内三账触及的全部任务行（含跨月创建的在途/历史任务）。
	TaskAttrs []Task
	// UsageByTask 窗口内逐调用实销按任务聚合。
	UsageByTask []TaskUsageAgg
	// ReservedByTask 当前活跃预留按任务聚合。
	ReservedByTask []TaskReservationAgg
}

// CostLedgerSnapshot 取成本与配额视图数据源（#354）：配额窗口 [since, until) +
// 实销窗口 [since, until) + 当前活跃预留（now）。租户谓词由 GORM 回调注入。
func (s *Store) CostLedgerSnapshot(ctx context.Context, since, until, now time.Time) (CostLedgerSnapshot, error) {
	return costLedgerSnapshot(s, ctx, since, until, now)
}
