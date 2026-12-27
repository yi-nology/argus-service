// service_impl_cost_attr.go —— 成本视图归因：冻结计划解析、权重分摊辅助。

package service

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

// costStepPlan 单步骤归因事实（result_json.workflow.steps 优先，缺省回退快照步骤）。
type costStepPlan struct {
	Step       string
	Bot        string
	Status     string
	DurationMS int64
	TokensUsed int64
	CostUSD    float64
	FromResult bool
}

// costTaskAttribution 单任务归因计划（工作流步骤或非工作流 Bot 身份）。
type costTaskAttribution struct {
	workflow string
	version  int
	steps    []costStepPlan
	bots     []string
}

type costPlanSnapshotDoc struct {
	Delegated *struct {
		Slug string `json:"slug"`
	} `json:"delegated"`
	Bots []struct {
		Slug string `json:"slug"`
	} `json:"bots"`
	Workflow *struct {
		Slug    string `json:"slug"`
		Version int    `json:"version"`
		Steps   []struct {
			ID  string `json:"id"`
			Bot string `json:"bot"`
		} `json:"steps"`
	} `json:"workflow"`
}

// resolveCostAttribution 解析任务冻结计划（result workflow 优先于快照 workflow，
// 非工作流取 delegated / bots / artifacts bot_slug）。
func resolveCostAttribution(task *storage.Task) costTaskAttribution {
	var out costTaskAttribution
	if task == nil {
		return out
	}
	var snap costPlanSnapshotDoc
	if raw := strings.TrimSpace(storage.DecodeJSONMap(task.ArtifactsJSON)[plugin.ArtifactReviewPlanSnapshot]); raw != "" {
		_ = json.Unmarshal([]byte(raw), &snap)
	}
	// result_json.workflow（wf_step 成本归因落盘面）优先：带状态/成本/耗时。
	var result struct {
		Workflow *plugin.WorkflowRunSummary `json:"workflow"`
	}
	if strings.TrimSpace(task.ResultJSON) != "" {
		_ = json.Unmarshal([]byte(task.ResultJSON), &result)
	}
	if result.Workflow != nil && len(result.Workflow.Steps) > 0 {
		out.workflow = result.Workflow.Slug
		out.version = result.Workflow.Version
		for _, st := range result.Workflow.Steps {
			out.steps = append(out.steps, costStepPlan{
				Step: st.ID, Bot: st.Bot, Status: st.Status,
				DurationMS: st.DurationMS, TokensUsed: int64(st.TokensUsed),
				CostUSD: st.CostUSD, FromResult: true,
			})
		}
	}
	if snap.Workflow != nil {
		if out.workflow == "" {
			out.workflow = snap.Workflow.Slug
		}
		if out.version == 0 {
			out.version = snap.Workflow.Version
		}
		if len(out.steps) == 0 {
			for _, st := range snap.Workflow.Steps {
				out.steps = append(out.steps, costStepPlan{Step: st.ID, Bot: st.Bot})
			}
		}
	}
	if len(out.steps) > 0 {
		return out
	}
	// 非工作流：delegated 单 Bot > bots 列表 > artifacts bot_slug。
	if snap.Delegated != nil && strings.TrimSpace(snap.Delegated.Slug) != "" {
		out.bots = []string{strings.TrimSpace(snap.Delegated.Slug)}
		return out
	}
	seen := map[string]bool{}
	for _, b := range snap.Bots {
		slug := strings.TrimSpace(b.Slug)
		if slug != "" && !seen[slug] {
			seen[slug] = true
			out.bots = append(out.bots, slug)
		}
	}
	if len(out.bots) == 0 {
		if slug := strings.TrimSpace(storage.DecodeJSONMap(task.ArtifactsJSON)[plugin.ArtifactBotSlug]); slug != "" {
			out.bots = []string{slug}
		}
	}
	return out
}

// stepAllocWeights 步骤分摊权重：wf_step 成本（>0）→ 步骤 tokens（>0）→ 等权。
// allocIdx 为参与分摊的步骤下标（已排除 skipped）。
func stepAllocWeights(steps []costStepPlan, allocIdx []int) []float64 {
	if len(allocIdx) == 0 {
		return nil
	}
	costW := make([]float64, len(allocIdx))
	var costSum float64
	for i, si := range allocIdx {
		if steps[si].FromResult && steps[si].CostUSD > 0 {
			costW[i] = steps[si].CostUSD
			costSum += steps[si].CostUSD
		}
	}
	if costSum > 0 {
		return costW
	}
	tokW := make([]float64, len(allocIdx))
	var tokSum float64
	for i, si := range allocIdx {
		if steps[si].FromResult && steps[si].TokensUsed > 0 {
			tokW[i] = float64(steps[si].TokensUsed)
			tokSum += tokW[i]
		}
	}
	if tokSum > 0 {
		return tokW
	}
	eq := make([]float64, len(allocIdx))
	for i := range eq {
		eq[i] = 1
	}
	return eq
}

// allocateInt64 按权重整数分摊（最大余数法），分摊合计严格等于 total。
func allocateInt64(total int64, weights []float64) []int64 {
	n := len(weights)
	out := make([]int64, n)
	if n == 0 || total == 0 {
		return out
	}
	sum := 0.0
	for _, w := range weights {
		if w > 0 {
			sum += w
		}
	}
	if sum <= 0 {
		base := total / int64(n)
		rem := total % int64(n)
		for i := range out {
			out[i] = base
			if int64(i) < rem {
				out[i]++
			}
		}
		return out
	}
	type frac struct {
		idx int
		rem float64
	}
	fracs := make([]frac, 0, n)
	var used int64
	for i, w := range weights {
		if w <= 0 {
			continue
		}
		exact := float64(total) * w / sum
		floor := int64(math.Floor(exact))
		out[i] = floor
		used += floor
		fracs = append(fracs, frac{idx: i, rem: exact - float64(floor)})
	}
	remain := total - used
	sort.SliceStable(fracs, func(i, j int) bool { return fracs[i].rem > fracs[j].rem })
	for k := int64(0); k < remain && len(fracs) > 0; k++ {
		out[fracs[int(k)%len(fracs)].idx]++
	}
	return out
}

// allocateFloat 按权重浮点分摊（尾差收敛到最后一个正权重项），合计恒等。
func allocateFloat(total float64, weights []float64) []float64 {
	n := len(weights)
	out := make([]float64, n)
	if n == 0 || total == 0 {
		return out
	}
	sum := 0.0
	last := -1
	for i, w := range weights {
		if w > 0 {
			sum += w
			last = i
		}
	}
	if sum <= 0 {
		base := total / float64(n)
		for i := range out {
			if i == n-1 {
				out[i] = total - base*float64(n-1)
			} else {
				out[i] = base
			}
		}
		return out
	}
	acc := 0.0
	for i, w := range weights {
		if i == last {
			out[i] = total - acc
			continue
		}
		if w <= 0 {
			continue
		}
		out[i] = total * w / sum
		acc += out[i]
	}
	return out
}

func strconvItoa(v int) string { return strconv.Itoa(v) }
