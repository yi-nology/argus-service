// squad_consensus_outcome.go —— 共识成员 Outcome 收敛回填与跨轮元信息聚合
// （自 squad_consensus.go 拆出：过 400 行结构阈值；含 #291 状态聚合修复）。

package dispatch

import (
	"strings"

	"github.com/yi-nology/argus/internal/plugin"
)

// fillConsensusOutcomes 收尾回填 Outcome（#291）：最终轮失败 → Err（Notes 渲染
// 降级注明）且此前成功轮的发现/元信息仍随 Result 保留；全程未执行 → SkippedReason
// （绝不落成空成功）；跑过 → plugin.Result（含最差状态/覆盖/Notes/用量/产物；
// 无新发现也是合法空产出，计入 PluginsRun）。
func fillConsensusOutcomes(members []*consensusMember, outcomes []Outcome) {
	// 名字 → outcomes 下标（收尾回填）
	idxByName := map[string]int{}
	for i := range outcomes {
		idxByName[outcomes[i].Name] = i
	}
	for _, m := range members {
		i := idxByName[m.reg.Manifest.Name]
		o := &outcomes[i]
		switch {
		case m.lastErr != nil:
			o.Err = m.lastErr
			// 失败但此前成功轮已有发现/元信息：随 Result 保留（Merger 仍消费
			// Result，Err 另外渲染降级注明）；空失败保持 Result=nil。
			if len(m.collected) > 0 || m.hasMetadata() {
				o.Result = m.result()
			}
		case !m.ran:
			if m.skipped != "" {
				o.SkippedReason = m.skipped
			} else {
				o.SkippedReason = "共识未执行"
			}
		default:
			o.Result = m.result()
		}
	}
}

// hasMetadata 是否有跨轮累计的执行完整性元信息（决定失败时是否附带 Result）。
func (m *consensusMember) hasMetadata() bool {
	return m.status != "" || m.coverage != nil || len(m.notes) > 0 || m.usage != nil || len(m.artifact) > 0
}

// result 按成员累计状态组装 Result（Findings 与元信息一起，不丢覆盖/降级信号）。
func (m *consensusMember) result() *plugin.Result {
	res := &plugin.Result{
		Findings: m.collected,
		Status:   m.status,
		Coverage: m.coverage,
		Usage:    m.usage,
	}
	if len(m.notes) > 0 {
		res.Notes = strings.Join(m.notes, "\n")
	}
	if len(m.artifact) > 0 {
		res.Artifact = m.artifact
	}
	return res
}

// mergeConsensusCoverage 跨轮覆盖并集：同一变更集多轮覆盖取较宽口径（总量/
// 已审取最大），跳过清单去重并集，截断任一为真即真。nil 安全。
func mergeConsensusCoverage(dst, src *plugin.Coverage) *plugin.Coverage {
	if src == nil {
		return dst
	}
	if dst == nil {
		c := *src
		c.FilesSkipped = append([]string(nil), src.FilesSkipped...)
		return &c
	}
	if src.FilesTotal > dst.FilesTotal {
		dst.FilesTotal = src.FilesTotal
	}
	if src.FilesReviewed > dst.FilesReviewed {
		dst.FilesReviewed = src.FilesReviewed
	}
	dst.Truncated = dst.Truncated || src.Truncated
	for _, f := range src.FilesSkipped {
		if !containsString(dst.FilesSkipped, f) {
			dst.FilesSkipped = append(dst.FilesSkipped, f)
		}
	}
	return dst
}

// mergeConsensusUsage 跨轮用量累加（仅 Reported 的轮次计入）。
func mergeConsensusUsage(dst, src *plugin.HarnessUsage) *plugin.HarnessUsage {
	if src == nil || !src.Reported {
		return dst
	}
	if dst == nil {
		c := *src
		return &c
	}
	dst.Reported = true
	dst.InputTokens += src.InputTokens
	dst.OutputTokens += src.OutputTokens
	dst.ToolCalls += src.ToolCalls
	return dst
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
