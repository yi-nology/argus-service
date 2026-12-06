package runner

import (
	"context"
	"fmt"

	"github.com/oagentkit/llm"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/workflow/requirement"
)

// runWorkflowByMode 按执行模式路由（V11 B3）：
//   - delegated：单 Harness 全量审查（不跑 R1/R2/R3、不 fan-out）；
//   - native（默认）：现有 Run/RunReviewOnly。
//
// review_harness 缺失/未装配/停用由 RunDelegated 的 HarnessSelection
// fail-closed 处理——**不回退 native**（静默回退等于偷换执行引擎）。
func runWorkflowByMode(ctx context.Context, task *storage.Task, wf *requirement.Workflow,
	ptask *plugin.Task, budget *llm.Budget, knobs taskKnobs) (*plugin.WorkflowOutput, error) {
	if knobs.reviewExecution == "delegated" {
		if knobs.reviewHarness == "" {
			return nil, fmt.Errorf("delegated 模式必须配置 review_harness")
		}
		return wf.RunDelegated(ctx, *ptask, budget, knobs.reviewHarness)
	}
	switch task.Kind {
	case domain.TaskKindRequirementCompliance:
		return wf.Run(ctx, *ptask, budget)
	default: // code_review / visual_check：R4+R5 only
		return wf.RunReviewOnly(ctx, *ptask, budget)
	}
}
