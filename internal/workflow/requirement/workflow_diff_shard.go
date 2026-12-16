package requirement

import (
	"context"
	"fmt"

	"github.com/oagentkit/llm"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
)

// diffShardReview #221 分片补审：仅在 ARGUS_DIFF_SHARD_REVIEW 开启且 diff 被
// 预算截断时，对未纳入审查的文件分片再跑一轮 R4，findings 合并回主 Merger。
// 返回补审 outcomes 与覆盖文件集（默认关时返回 nil，零副作用）。
func (w *Workflow) diffShardReview(ctx context.Context, task plugin.Task,
	sel []dispatch.Selection, budget *llm.Budget) ([]dispatch.Outcome, map[string]bool) {
	if !w.DiffShardReview || task.Diff == nil || len(task.Diff.Omitted) == 0 || len(sel) == 0 {
		return nil, nil
	}
	shards := plugin.BuildDiffShards(task.Diff.Omitted, plugin.MaxDiffShardRunes)
	if len(shards) == 0 {
		return nil, nil
	}
	var outs []dispatch.Outcome
	for _, sh := range shards {
		st := task
		d := *task.Diff
		d.Text = sh.Text
		d.Truncated = false
		d.Omitted = nil
		d.Unreviewed = nil
		st.Diff = &d
		outs = append(outs, w.Dispatcher.Run(ctx, st, sel, budget)...)
	}
	covered := plugin.CoveredByShards(shards)
	w.diffShardNotes = append(w.diffShardNotes,
		fmt.Sprintf("diff 超预算分片补审：%d 个未审文件分 %d 片补审（ARGUS_DIFF_SHARD_REVIEW）",
			len(task.Diff.Omitted), len(shards)))
	w.diffShardCovered = covered
	return outs, covered
}
