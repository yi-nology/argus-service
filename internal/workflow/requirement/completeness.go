// completeness.go —— R5 完备性裁判判定（v3.11.0，G4，对应 REPORT.md「是否审完」缺口）。
//
// 职责分界：R5 真值表管「结论对不对」，本文件管「审得全不全」——插件超时/熔断
// 降级、diff 截断、预算裁剪、R3 unverifiable 堆积、AC 漏判这些「乐观截断」，
// R5 此前不会拦截 APPROVE（R5.0 只管零插件全缺的极端形态）。
//
// 铁律对齐：全部检查是确定性 Go 代码（读运行时事实，不调模型）；产出是结构化
// 完备性报告，动作只有三种且都不直接改写 findings——附注（annotate，默认）、
// 降级门（demote，配置开启时 APPROVE→COMMENT，rule=R5.C）、受限补审（retry，
// 配置开启时对失败插件重试一次，由 workflow 在 fan-out 后执行）。

package requirement

import (
	"fmt"
	"slices"
	"strings"

	"github.com/oagentkit/guardx/logredact"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
)

// unverifiableRatioThreshold unverifiable 占比判定阈值（过半 = 大面积不可判定）。
const unverifiableRatioThreshold = 0.5

// CompletenessOptions 完备性裁判的场景开关（V13.1）：
//   - RequireCoverage delegated/Harness-native 场景：Coverage=nil 视为未提供
//     完成证明（native 存量保持「nil 不单独失败」兼容）；
//   - Scope Argus 生成的审查范围，用于对账自报 coverage 的分母与缺口。
type CompletenessOptions struct {
	RequireCoverage bool
	Scope           *plugin.ReviewScope
	// DiffShardCovered 分片补审已覆盖的未审文件集合（#239）：全部未审文件被
	// 覆盖且无文件内容腰斩时，diff_truncated 判通过；默认 nil 行为不变。
	DiffShardCovered map[string]bool
}

// JudgeCompleteness 完备性检查（纯函数，确定性）。
//   - sel：本轮选中插件（lock 标识来源）；
//   - outcomes：fan-out（含受限补审后）的最终结果；
//   - pruned：预算裁剪名单（Dispatcher.PruneByBudget 返回）；
//   - spec/report：R1/R3 产物（可为 nil——nil 本身是覆盖缺口信号）。
func JudgeCompleteness(sel []dispatch.Selection, outcomes []dispatch.Outcome, pruned []string,
	task plugin.Task, spec *plugin.RequirementSpec, report *plugin.ComplianceReport,
	opts ...CompletenessOptions) *plugin.CompletenessReport {

	var opt CompletenessOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	rep := &plugin.CompletenessReport{OK: true}
	fail := func(check, detail string) {
		rep.OK = false
		rep.Failures = append(rep.Failures, detail)
		rep.Items = append(rep.Items, plugin.CompletenessItem{Check: check, OK: false, Detail: detail})
	}
	pass := func(check, detail string) {
		rep.Items = append(rep.Items, plugin.CompletenessItem{Check: check, OK: true, Detail: detail})
	}

	// 1. diff 截断
	checkDiffTruncated(task, opt, fail, pass)
	// 2. 插件未产出（超时/熔断/预算/错误）——R5.0 管全缺，这里管部分缺失
	checkPluginsMissing(sel, outcomes, pruned, fail, pass)
	// 3. AC 覆盖 + unverifiable 占比（R3 失败/缺席 = 全部未覆盖）
	checkACCoverage(spec, report, fail, pass)
	// 4. reviewer 自报降级（ReAct 落单轮等——审查强度低于名义配置）
	checkReviewerDegraded(outcomes, fail, pass)
	// 5. 执行状态不完整（V11 B1：partial/uncertain 有产出但覆盖不完整）
	checkExecutionPartial(outcomes, fail, pass)
	// 6. 自报覆盖缺口（V11 B1：reviewed < total / truncated）
	checkCoverageGap(outcomes, fail, pass)
	// 7. 覆盖证据与 Argus ReviewScope 对账（V13.1，仅 RequireCoverage 场景）
	if opt.RequireCoverage {
		checkCoverageScope(outcomes, opt.Scope, fail, pass)
	}

	return rep
}

// taskReviewScope 解析任务 artifacts 里的审查范围（缺失/非法 = nil）。
func taskReviewScope(task plugin.Task) *plugin.ReviewScope {
	return plugin.ParseReviewScope(task.Artifacts[plugin.ArtifactReviewScope])
}

// checkCoverageScope 检查 7：覆盖证据必须存在且与审查范围对账。
// 自报 10/10 但范围 100 个文件、skipped 越界/重复、reviewed+skipped 不闭合
// 都判失败——覆盖不能只靠执行体自洽。
func checkCoverageScope(outcomes []dispatch.Outcome, scope *plugin.ReviewScope,
	fail, pass func(check, detail string)) {
	var problems []string
	for _, o := range outcomes {
		if o.Result == nil {
			continue // 未产出由 plugins_missing 记
		}
		c := o.Result.Coverage
		if c == nil {
			problems = append(problems, o.Name+"（未报告覆盖范围）")
			continue
		}
		if scope == nil {
			continue
		}
		if err := scope.VerifyCoverage(c); err != nil {
			problems = append(problems, fmt.Sprintf("%s（%s）", o.Name, err.Error()))
		}
	}
	if len(problems) > 0 {
		slices.Sort(problems)
		fail(plugin.CheckCoverageScope, "覆盖证据未通过范围对账："+strings.Join(problems, "、"))
		return
	}
	pass(plugin.CheckCoverageScope, "")
}

// checkDiffTruncated 检查 1：diff 超限截断（乐观截断信号，截掉的部分未被审查）。
// #239：分片补审覆盖全部未审文件且无文件内容腰斩时判通过；仍有剩余未审文件列出。
func checkDiffTruncated(task plugin.Task, opt CompletenessOptions, fail, pass func(check, detail string)) {
	if task.Diff == nil || !task.Diff.Truncated {
		pass(plugin.CheckDiffTruncated, "")
		return
	}
	if task.Diff.PartialTruncated {
		fail(plugin.CheckDiffTruncated, "diff 超过上限被截断（存在文件内容截断，分片补审不覆盖），本次审查仅覆盖保留部分")
		return
	}
	remaining := unreviewedAfterShards(task.Diff, opt.DiffShardCovered)
	if len(task.Diff.Unreviewed) > 0 && len(remaining) == 0 {
		pass(plugin.CheckDiffTruncated, "")
		return
	}
	detail := "diff 超过上限被截断，本次审查仅覆盖保留部分"
	if len(remaining) > 0 {
		shown := remaining
		if len(shown) > 5 {
			shown = shown[:5]
		}
		suffix := ""
		if len(remaining) > len(shown) {
			suffix = fmt.Sprintf(" 等 %d 个", len(remaining))
		}
		detail = fmt.Sprintf("diff 超过上限被截断，仍有 %d 个未审文件未覆盖：%s%s",
			len(remaining), strings.Join(shown, ", "), suffix)
	}
	fail(plugin.CheckDiffTruncated, detail)
}

// unreviewedAfterShards 扣除分片补审已覆盖文件后的剩余未审清单（#239）。
func unreviewedAfterShards(diff *plugin.DiffContext, covered map[string]bool) []string {
	if diff == nil || len(diff.Unreviewed) == 0 {
		return nil
	}
	var out []string
	for _, p := range diff.Unreviewed {
		if covered != nil && covered[p] {
			continue
		}
		out = append(out, p)
	}
	return out
}

// checkPluginsMissing 检查 2：插件未产出（超时/熔断/预算/错误）——部分缺失面；
// lockRepoConfig 锁定插件缺产出单独成项（一票否决级信号）。
func checkPluginsMissing(sel []dispatch.Selection, outcomes []dispatch.Outcome, pruned []string,
	fail, pass func(check, detail string)) {
	lockNames := map[string]bool{}
	for _, s := range sel {
		// #286：零值 Selection（Reg=nil）在跳过节点/降级调用方可能出现——
		// 完备性裁判不得因此 nil 解引用 panic（未解析执行体不构成 lock 插件）。
		if s.Reg == nil {
			continue
		}
		if s.Reg.LockRepoConfig {
			lockNames[s.Reg.Manifest.Name] = true
		}
	}
	var missing, missingLock []string
	for _, o := range outcomes {
		if o.SkippedReason == "" && o.Err == nil {
			continue
		}
		if o.ExpectedSkip {
			// 工作流语义性跳过（条件未命中/required 上游未执行）不是执行体缺失；
			// 上游真实失败已单独计入，这里不重复制造噪声。
			continue
		}
		missing = append(missing, fmt.Sprintf("%s（%s）", o.Name, outcomeFailureReason(o)))
		if lockNames[o.Name] {
			missingLock = append(missingLock, o.Name)
		}
	}
	missing = append(missing, prunedNotes(pruned)...)
	if len(missing) > 0 {
		slices.Sort(missing)
		fail(plugin.CheckPluginsMissing, "以下插件未实际产出："+strings.Join(missing, "、"))
	} else {
		pass(plugin.CheckPluginsMissing, "")
	}
	if len(missingLock) > 0 {
		slices.Sort(missingLock)
		fail(plugin.CheckLockPluginMissing, "lockRepoConfig 锁定插件未产出："+strings.Join(missingLock, "、"))
	} else {
		pass(plugin.CheckLockPluginMissing, "")
	}
}

// checkACCoverage 检查 3：AC 覆盖缺口 + unverifiable 占比（R3 失败/缺席 =
// 全部未覆盖）；占比过半再按「运行中断可救 / 真不可判定」分档措辞。
func checkACCoverage(spec *plugin.RequirementSpec, report *plugin.ComplianceReport,
	fail, pass func(check, detail string)) {
	if spec == nil || len(spec.ACs) == 0 {
		return
	}
	judged := map[string]bool{}
	if report != nil {
		for _, c := range report.Checks {
			judged[c.ID] = true
		}
	}
	var uncovered []string
	for _, ac := range spec.ACs {
		if !judged[ac.ID] {
			uncovered = append(uncovered, ac.ID)
		}
	}
	if len(uncovered) > 0 {
		fail(plugin.CheckACUncovered, "验收条目未被 R3 判定覆盖："+strings.Join(uncovered, "、"))
	} else {
		pass(plugin.CheckACUncovered, "")
	}
	if report != nil && len(report.Checks) > 0 {
		uv, uvRuntime := 0, 0
		for _, c := range report.Checks {
			if c.Status == plugin.ACUnverifiable {
				uv++
				if plugin.IsRuntimeFailDetail(c.Detail) {
					uvRuntime++
				}
			}
		}
		if ratio := float64(uv) / float64(len(report.Checks)); ratio > unverifiableRatioThreshold {
			switch {
			case uvRuntime == uv:
				// 全量运行中断：不可验证是假象，重跑即救——此时"拆 PR"建议误导人。
				// v5.7.1：不再断言"直接重跑即可"——持续限流下重跑两连灭的实弹
				// 教训（jianmu MR47），措辞改错峰且中性。
				fail(plugin.CheckUnverifiableRatio, fmt.Sprintf(
					"R3 判定 unverifiable 占比 %.0f%%（%d/%d）——均为本轮运行中断（限流/超时类瞬时故障）：判定作废、非需求不可验证，建议错峰重跑任务，无需拆分 PR",
					ratio*100, uv, len(report.Checks)))
			case uvRuntime > 0:
				fail(plugin.CheckUnverifiableRatio, fmt.Sprintf(
					"R3 判定 unverifiable 占比 %.0f%%（%d/%d）——其中 %d 条系运行中断（重跑可救），其余建议拆分 PR 或补充预览环境",
					ratio*100, uv, len(report.Checks), uvRuntime))
			default:
				fail(plugin.CheckUnverifiableRatio, fmt.Sprintf(
					"R3 判定 unverifiable 占比 %.0f%%（%d/%d）——大面积不可判定，建议拆分 PR 或补充预览环境",
					ratio*100, uv, len(report.Checks)))
			}
		} else {
			pass(plugin.CheckUnverifiableRatio, "")
		}
	}
}

// checkReviewerDegraded 检查 4：reviewer 自报降级（ReAct 落单轮等——审查强度
// 低于名义配置，产出可信度打折）。
func checkReviewerDegraded(outcomes []dispatch.Outcome, fail, pass func(check, detail string)) {
	var degraded []string
	for _, o := range outcomes {
		if o.Result != nil && strings.Contains(o.Result.Notes, plugin.DegradationMarker) {
			degraded = append(degraded, o.Name)
		}
	}
	if len(degraded) > 0 {
		fail(plugin.CheckReviewerDegraded, "以下插件自报审查降级："+strings.Join(degraded, "、"))
	} else {
		pass(plugin.CheckReviewerDegraded, "")
	}
}

// outcomeFailureReason 未产出原因摘要：跳过原因原样；错误按状态归类并带脱敏
// 截断后的根因文本（避免报告只写“执行失败”无法定位 timeout/429/上游错误）。
func outcomeFailureReason(o dispatch.Outcome) string {
	if o.SkippedReason != "" {
		return o.SkippedReason
	}
	if o.Err == nil {
		return "执行失败"
	}
	label := "执行失败"
	switch plugin.StatusFromError(o.Err) {
	case plugin.StatusTimeout:
		label = "超时"
	case plugin.StatusCancelled:
		label = "已取消"
	case plugin.StatusUnsupported:
		label = "不支持"
	}
	msg := strings.Join(strings.Fields(logredact.Redact(o.Err.Error())), " ")
	if rs := []rune(msg); len(rs) > 120 {
		msg = string(rs[:120]) + "…"
	}
	if msg == "" || msg == label || msg == "执行失败" {
		return label
	}
	return label + "：" + msg
}

// prunedNotes 预算裁剪名单转未产出描述（与 outcome 缺失同一口径）。
func prunedNotes(pruned []string) []string {
	out := make([]string, 0, len(pruned))
	for _, name := range pruned {
		out = append(out, fmt.Sprintf("%s（token 预算裁剪）", name))
	}
	return out
}

// checkExecutionPartial 检查 5：执行状态 partial/uncertain（有产出但覆盖不完整）。
// 未执行（SkippedReason）与 failed/timeout/cancelled/unsupported 不进本项——
// 它们已由 plugins_missing 记「无产出」，重复失败只会掩盖真正的部分完成信号。
func checkExecutionPartial(outcomes []dispatch.Outcome, fail, pass func(check, detail string)) {
	var partial []string
	for _, o := range outcomes {
		switch st := o.Status(); st {
		case plugin.StatusPartial, plugin.StatusUncertain:
			partial = append(partial, fmt.Sprintf("%s(%s)", o.Name, st))
		}
	}
	if len(partial) > 0 {
		slices.Sort(partial)
		fail(plugin.CheckExecutionPartial, "以下插件只完成部分审查："+strings.Join(partial, "、"))
	} else {
		pass(plugin.CheckExecutionPartial, "")
	}
}

// checkCoverageGap 检查 6：插件自报覆盖缺口（reviewed < total 或 truncated）。
func checkCoverageGap(outcomes []dispatch.Outcome, fail, pass func(check, detail string)) {
	var gaps []string
	for _, o := range outcomes {
		if o.Result == nil || o.Result.Coverage == nil {
			continue
		}
		c := o.Result.Coverage
		gap, _ := c.Gap()
		if !gap {
			continue
		}
		detail := fmt.Sprintf("%s(%d/%d 文件", o.Name, c.FilesReviewed, c.FilesTotal)
		if c.Truncated {
			detail += "，截断"
		}
		gaps = append(gaps, detail+")")
	}
	if len(gaps) > 0 {
		slices.Sort(gaps)
		fail(plugin.CheckCoverageGap, "以下插件覆盖不完整："+strings.Join(gaps, "、"))
	} else {
		pass(plugin.CheckCoverageGap, "")
	}
}
