// delegated_baseline.go —— 完整委派模式的需求基线冻结与一致性核验（V13.1）。
//
// 信任边界：Harness 可以判断需求是否实现，但不能单方面定义或改写验收基线。
// requirement 任务进入 delegated 前由 Argus R1 冻结 AC（或复用已冻结产物），
// Harness 返回的 requirement_spec 必须逐条保留基线 AC 的 ID 与文本，
// compliance_report 必须覆盖全部基线 ID；缺失即任务失败，不进入 R5 放行。

package requirement

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

const (
	// DelegatedModeCodeReview 代码审查模式：不要求需求基线，Harness 只产
	// findings/coverage（envelope 仍强制，保证覆盖与状态可对账）。
	DelegatedModeCodeReview = "code_review"
	// DelegatedModeRequirement 需求验收模式：Argus 冻结 AC，Harness 负责判定。
	DelegatedModeRequirement = "requirement_review"
)

// delegatedMode 按任务类型判定委派模式。requirement_compliance 必须有基线；
// 其余（code_review/visual_check）按代码审查处理。
func delegatedMode(task plugin.Task) string {
	if task.Kind == domain.TaskKindRequirementCompliance {
		return DelegatedModeRequirement
	}
	return DelegatedModeCodeReview
}

// baselineFromTask 取已冻结的需求基线：优先 task.Requirement（native R1 或
// 上游直接注入），其次任务 artifacts 里的 requirement_spec 检查点（同任务
// 重试免重复 R1）。均无有效 AC 时返回 nil。
func baselineFromTask(task plugin.Task) *plugin.RequirementSpec {
	if task.Requirement != nil && len(task.Requirement.ACs) > 0 {
		return task.Requirement
	}
	raw := strings.TrimSpace(task.Artifacts[plugin.ArtifactRequirementSpec])
	if raw == "" {
		return nil
	}
	var spec plugin.RequirementSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil || len(spec.ACs) == 0 {
		return nil
	}
	return &spec
}

// freezeBaseline 归一化并冻结需求基线：复制 AC、补齐空 ID、重铸重复 ID
// （按配置序生成 AC-<n>），不改写文本。返回 nil 仅当输入 nil。
func freezeBaseline(spec *plugin.RequirementSpec) *plugin.RequirementSpec {
	if spec == nil {
		return nil
	}
	out := &plugin.RequirementSpec{
		Source:    spec.Source,
		IssueRefs: slices.Clone(spec.IssueRefs),
		Ambiguous: slices.Clone(spec.Ambiguous),
		ACs:       make([]plugin.AcceptanceCriterion, 0, len(spec.ACs)),
	}
	seen := make(map[string]bool, len(spec.ACs))
	for i, ac := range spec.ACs {
		id := strings.TrimSpace(ac.ID)
		if id == "" || seen[id] {
			for n := i + 1; ; n++ {
				cand := fmt.Sprintf("AC-%d", n)
				if !seen[cand] {
					id = cand
					break
				}
			}
		}
		seen[id] = true
		out.ACs = append(out.ACs, plugin.AcceptanceCriterion{ID: id, Text: ac.Text})
	}
	return out
}

// verifyBaselineCoverage 确定性核验 Harness 产物是否忠于基线：
//   - requirement_spec 必须包含全部基线 AC ID，且同 ID 文本不得改写；
//   - compliance_report 必须覆盖全部基线 AC ID；
//   - ID 空/重复一律拒绝（歧义报告无法对账）。
//
// 任一不满足都返回错误（调用方按任务失败处理，不进入 R5）。
func verifyBaselineCoverage(base, spec *plugin.RequirementSpec, report *plugin.ComplianceReport) error {
	if base == nil || len(base.ACs) == 0 {
		return fmt.Errorf("需求基线为空，无法验收")
	}
	if spec == nil {
		return fmt.Errorf("harness 未返回 requirement_spec（需求任务必须有验收基线）")
	}
	if report == nil {
		return fmt.Errorf("harness 未返回 compliance_report（需求任务必须有 AC 判定）")
	}

	baseIDs := make([]string, 0, len(base.ACs))
	baseText := make(map[string]string, len(base.ACs))
	for _, ac := range base.ACs {
		id := strings.TrimSpace(ac.ID)
		if id == "" {
			return fmt.Errorf("基线 AC 缺少 ID，拒绝验收")
		}
		baseIDs = append(baseIDs, id)
		baseText[id] = normalizeACText(ac.Text)
	}

	got := make(map[string]string, len(spec.ACs))
	for _, ac := range spec.ACs {
		id := strings.TrimSpace(ac.ID)
		if id == "" {
			return fmt.Errorf("requirement_spec 存在空 ID 的 AC")
		}
		if _, dup := got[id]; dup {
			return fmt.Errorf("requirement_spec 的 AC ID 重复：%s", id)
		}
		got[id] = normalizeACText(ac.Text)
	}

	var missing, rewritten []string
	for _, id := range baseIDs {
		text, ok := got[id]
		if !ok {
			missing = append(missing, id)
			continue
		}
		if text == "" || text != baseText[id] {
			rewritten = append(rewritten, id)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("requirement_spec 漏掉基线 AC：%s（Harness 不得增删基线验收项）",
			strings.Join(missing, "、"))
	}
	if len(rewritten) > 0 {
		return fmt.Errorf("requirement_spec 改写了基线 AC 文本：%s（基线只能原样引用）",
			strings.Join(rewritten, "、"))
	}

	checks := make(map[string]bool, len(report.Checks))
	for _, c := range report.Checks {
		id := strings.TrimSpace(c.ID)
		if id == "" {
			return fmt.Errorf("compliance_report 存在空 ID 的判定")
		}
		if checks[id] {
			return fmt.Errorf("compliance_report 的判定 ID 重复：%s", id)
		}
		checks[id] = true
	}
	missing = missing[:0]
	for _, id := range baseIDs {
		if !checks[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("compliance_report 未覆盖基线 AC：%s（每条基线都必须有判定）",
			strings.Join(missing, "、"))
	}
	return nil
}

// normalizeACText 折叠空白后比较（保留大小写与标点——文本身份不改写）。
func normalizeACText(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}
