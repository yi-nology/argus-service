// orchestration.go —— V13-a 工作流执行器：按 needs 拓扑分层，层内并发执行
// 单 Harness Bot 步骤；cross_review 步骤读取上游 findings。全部步骤的 outcomes
// 交给既有 Merger/R5（裁决规则不变）。
package requirement

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/oagentkit/llm"
	"github.com/oekit/concurrency/async"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
)

// OrchestrationStep runner 解析后的单步计划（Bot 已是显式 Selection）。
type OrchestrationStep struct {
	ID         string
	BotSlug    string
	BotVersion int
	Mode       string // review | cross_review
	Needs      []string
	InputFrom  []string
	Selection  dispatch.Selection
}

// runOrchestration 执行 DAG；返回与步骤配置顺序一致的 sel/outcomes 与摘要。
func (w *Workflow) runOrchestration(ctx context.Context, task plugin.Task, budget *llm.Budget) (
	sel []dispatch.Selection, outcomes []dispatch.Outcome, summaries []plugin.WorkflowStepSummary, notes []string, err error) {
	if w.Dispatcher == nil {
		return nil, nil, nil, nil, fmt.Errorf("workflow: 插件登记簿未装配")
	}
	steps := w.OrchestrationSteps
	layers, err := orchestrationLayers(steps)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	index := make(map[string]int, len(steps))
	for i := range steps {
		index[steps[i].ID] = i
	}
	sel = make([]dispatch.Selection, len(steps))
	outcomes = make([]dispatch.Outcome, len(steps))
	summaries = make([]plugin.WorkflowStepSummary, len(steps))
	ready := make([]bool, len(steps))
	var mu sync.Mutex // 只保护 notes（map/slice 按 index 写，天然隔离）
	maxParallel := w.OrchestrationMaxParallel
	if maxParallel <= 0 {
		maxParallel = 3
	}
	sem := make(chan struct{}, maxParallel)

	prevFindings := func(inputFrom []string) (string, []string) {
		var missing []string
		var parts []string
		for _, id := range inputFrom {
			i, ok := index[id]
			if !ok || !ready[i] || outcomes[i].Result == nil {
				missing = append(missing, id)
				continue
			}
			findings := outcomes[i].Result.Findings
			if len(findings) == 0 {
				continue
			}
			var b strings.Builder
			fmt.Fprintf(&b, "### 步骤 %s（%s）的审查发现\n", id, steps[i].BotSlug)
			for j, f := range findings {
				if j >= 20 {
					fmt.Fprintf(&b, "- …其余 %d 条省略\n", len(findings)-20)
					break
				}
				comment := strings.TrimSpace(f.Comment)
				if len(comment) > 300 {
					comment = comment[:300] + "…"
				}
				fmt.Fprintf(&b, "- [%s] %s:%d %s\n", strings.ToUpper(f.Severity), f.File, f.Line, comment)
			}
			parts = append(parts, b.String())
		}
		text := strings.Join(parts, "\n")
		if len(text) > 8<<10 {
			text = text[:8<<10] + "\n…（输入已截断）\n"
		}
		return text, missing
	}

	for _, layer := range layers {
		var wg sync.WaitGroup
		for _, id := range layer {
			i := index[id]
			st := steps[i]
			wg.Add(1)
			async.GoSafe(func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()

				stepTask := cloneTaskForStep(task)
				stepTask.Artifacts[plugin.ArtifactWorkflowSlug] = w.OrchestrationSlug
				stepTask.Artifacts[plugin.ArtifactWorkflowVersion] = fmt.Sprint(w.OrchestrationVersion)
				stepTask.Artifacts["workflow_step"] = st.ID
				if st.Mode == "cross_review" {
					text, missing := prevFindings(st.InputFrom)
					if text != "" {
						stepTask.Artifacts[plugin.ArtifactWorkflowInput] = text
					}
					if len(missing) > 0 {
						mu.Lock()
						notes = append(notes, fmt.Sprintf("步骤 %s 的 input_from 缺少产出：%s", st.ID, strings.Join(missing, ",")))
						mu.Unlock()
					}
				}
				start := time.Now()
				outs := w.Dispatcher.Run(ctx, stepTask, []dispatch.Selection{st.Selection}, budget)
				dur := time.Since(start)
				if len(outs) == 0 {
					outs = []dispatch.Outcome{{Name: "bot:" + st.BotSlug, Manifest: st.Selection.Reg.Manifest,
						SkippedReason: "未返回执行结果"}}
				}
				o := outs[0]
				status := string(o.Status())
				switch {
				case o.SkippedReason != "":
					status = "skipped"
				case status == "":
					status = string(plugin.StatusCompleted)
				}
				if o.Err != nil {
					status = string(plugin.StatusFromError(o.Err))
				}
				findings := 0
				if o.Result != nil {
					findings = len(o.Result.Findings)
				}
				summaries[i] = plugin.WorkflowStepSummary{
					ID: st.ID, Bot: st.BotSlug, Version: st.BotVersion, Mode: st.Mode,
					Status: status, Findings: findings, DurationMS: dur.Milliseconds(),
				}
				if o.SkippedReason != "" {
					summaries[i].Note = o.SkippedReason
				} else if o.Err != nil {
					summaries[i].Note = o.Err.Error()
				}
				sel[i] = st.Selection
				outcomes[i] = o
				ready[i] = true
			})
		}
		wg.Wait()
	}
	return sel, outcomes, summaries, notes, nil
}

// orchestrationLayers Kahn 分层（配置顺序稳定）；有环/缺失依赖报错。
func orchestrationLayers(steps []OrchestrationStep) ([][]string, error) {
	index := make(map[string]int, len(steps))
	for i := range steps {
		index[steps[i].ID] = i
	}
	indeg := make([]int, len(steps))
	next := make([][]int, len(steps))
	for i := range steps {
		for _, dep := range steps[i].Needs {
			j, ok := index[dep]
			if !ok {
				return nil, fmt.Errorf("workflow: step %q 依赖不存在 %q", steps[i].ID, dep)
			}
			next[j] = append(next[j], i)
			indeg[i]++
		}
	}
	var layers [][]string
	done := 0
	for done < len(steps) {
		var layer []string
		var idxs []int
		for i := range steps {
			if indeg[i] == 0 {
				layer = append(layer, steps[i].ID)
				idxs = append(idxs, i)
			}
		}
		if len(layer) == 0 {
			return nil, fmt.Errorf("workflow: steps 存在环")
		}
		layers = append(layers, layer)
		for _, i := range idxs {
			indeg[i] = -1
			done++
			for _, nx := range next[i] {
				indeg[nx]--
			}
		}
	}
	return layers, nil
}

// cloneTaskForStep 克隆 Artifacts map（步骤注入不得污染任务/并发样本）。
func cloneTaskForStep(task plugin.Task) plugin.Task {
	m := make(map[string]string, len(task.Artifacts)+8)
	for k, v := range task.Artifacts {
		m[k] = v
	}
	task.Artifacts = m
	return task
}
