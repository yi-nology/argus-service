// orchestration_skip.go —— V13.1 编排步骤跳过判定与跳过节点 Selection 合成
// （自 orchestration.go 拆出：过 400 行结构阈值；含 #286 nil Reg 修复）。

package requirement

import (
	"fmt"
	"strings"

	"github.com/oagentkit/guardx/logredact"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
)

// stepSkipReason 判定步骤是否应跳过（含 required 依赖传播）：
//   - 自身条件未命中（st.Skipped）；
//   - needs 中任一上游未成功产出 → required 依赖阻断；
//   - cross_review 的 input_from 任一缺失 → 无输入不得执行。
func stepSkipReason(st OrchestrationStep, index map[string]int,
	outcomes []dispatch.Outcome) (string, bool) {
	if st.Skipped {
		reason := strings.TrimSpace(st.SkipReason)
		if reason == "" {
			reason = "触发条件未命中"
		}
		return reason, true
	}
	for _, dep := range st.Needs {
		j, ok := index[dep]
		if !ok {
			return fmt.Sprintf("依赖步骤 %s 不存在", dep), true
		}
		if reason, bad := outcomeUnavailable(outcomes[j]); bad {
			return fmt.Sprintf("required 上游步骤 %s 未完成（%s）", dep, reason), true
		}
	}
	if st.Mode == "cross_review" {
		for _, dep := range st.InputFrom {
			j, ok := index[dep]
			if !ok {
				return fmt.Sprintf("input_from 步骤 %s 不存在", dep), true
			}
			if reason, bad := outcomeUnavailable(outcomes[j]); bad {
				return fmt.Sprintf("input_from 步骤 %s 无可用产出（%s）", dep, reason), true
			}
		}
	}
	return "", false
}

// skippedStepSelection 跳过步骤的 Selection：保留配置的 lock/bot 元信息；
// 零值（快照重放跳过步骤未解析 Bot）时合成带非 nil Registration 的占位。
// R5 完备性裁判（s.Reg.LockRepoConfig）与 A/B 对比（s.Reg.Manifest.Mutex）
// 都直接读 s.Reg，零值 Selection 会让 R5 nil 解引用 panic（#286）。
func skippedStepSelection(st OrchestrationStep) dispatch.Selection {
	sel := st.Selection
	if sel.Reg != nil {
		if sel.Reason == "" {
			sel.Reason = "skipped"
		}
		return sel
	}
	name := strings.TrimSpace(st.BotSlug)
	if name == "" {
		name = st.ID
	}
	return dispatch.Selection{
		Reg: &dispatch.Registration{
			Manifest: plugin.AgentManifest{Name: name},
		},
		Reason: "skipped",
	}
}

// outcomeUnavailable 上游是否不具备可消费产出（跳过/失败/无结果/非成功终态）。
// partial 仍有有效 findings，按可用处理。
func outcomeUnavailable(o dispatch.Outcome) (string, bool) {
	if o.SkippedReason != "" {
		return logredact.Redact(o.SkippedReason), true
	}
	if o.Err != nil {
		return logredact.Redact(o.Err.Error()), true
	}
	if o.Result == nil {
		return "无产出", true
	}
	switch st := o.Status(); st {
	case plugin.StatusFailed, plugin.StatusTimeout, plugin.StatusCancelled,
		plugin.StatusUnsupported, plugin.StatusUncertain:
		return string(st), true
	}
	return "", false
}
