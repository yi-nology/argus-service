// pr_status.go —— PR 状态元数据标注（#217）：已合并/已关闭（事后评审）、草稿、
// 合并冲突/不可合入。opened/空且无草稿/冲突时全部返回空串（既有报告零漂移）；
// 纯展示提示，不参与任何裁决。

package reportview

import (
	"strings"

	"github.com/oagentkit/guardx/fence"
)

// 平台无关 PR 状态词（#217；渲染层只读展示——避免 reportview 反向依赖
// go-git-platform 受管包面，archcheck harness-module-dependency-direction）。
const (
	prStateMerged = "merged"
	prStateClosed = "closed"
)

// PRStatusNote 组合注记（报告头用）：状态 + 合并状态，空串表示无需注记。
func PRStatusNote(state, mergeStatus string, draft bool) string {
	var parts []string
	if lbl := PRStateLabel(state, draft); lbl != "" {
		parts = append(parts, "状态："+lbl)
	}
	if note := PRMergeNote(mergeStatus); note != "" {
		parts = append(parts, note)
	}
	return strings.Join(parts, "｜")
}

// PRStateLabel 状态短标签：merged/closed 注明「事后评审」，draft 注明「草稿」；
// opened/空/未知且非草稿返回空串。多标注用「 · 」连接。
func PRStateLabel(state string, draft bool) string {
	var parts []string
	switch strings.ToLower(strings.TrimSpace(state)) {
	case prStateMerged:
		parts = append(parts, "已合并（事后评审）")
	case prStateClosed:
		parts = append(parts, "已关闭（事后评审）")
	}
	if draft {
		parts = append(parts, "草稿（Draft）")
	}
	return strings.Join(parts, " · ")
}

// prMergeBenign 正常/瞬时合并状态：不渲染注记（GitHub mergeable / GitLab
// mergeable、checking 等；"not_open"/"draft_status"/"ci_still_running" 已由状态
// 或流水线段覆盖，避免正常 MR 噪音）。
var prMergeBenign = map[string]bool{
	"": true, "mergeable": true, "clean": true, "can_be_merged": true,
	"checking": true, "preparing": true, "unchecked": true, "unknown": true,
	"not_open": true, "draft_status": true, "ci_still_running": true,
}

// PRMergeNote 合并状态注记：冲突明确提示；其余非良性状态原样（不可信转义）提示
// 暂不可合入；良性/空返回空串。
func PRMergeNote(mergeStatus string) string {
	raw := strings.TrimSpace(mergeStatus)
	s := strings.ToLower(raw)
	if prMergeBenign[s] {
		return ""
	}
	switch s {
	case "conflicting", "conflict", "dirty", "cannot_be_merged", "need_rebase":
		return "合并状态：存在冲突（目标分支已变更或存在冲突，diff 可能非最终形态）"
	default:
		// 平台状态词应为枚举 token；超出安全字符集（可能来自 webhook 不可信
		// 字段）不回显原文，避免 HTML/注入面（EscapeUntrusted 不处理裸标签）。
		if !safeMergeToken(raw) {
			return "合并状态：非良性状态（暂不可合入，仅供参考，不改变裁决）"
		}
		return "合并状态：" + fence.EscapeUntrusted(raw) + "（暂不可合入，仅供参考，不改变裁决）"
	}
}

// safeMergeToken 合并状态原文回显白名单：字母数字与 . _ : / - 且 ≤64 字符。
func safeMergeToken(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '_', r == ':', r == '/', r == '-':
		default:
			return false
		}
	}
	return true
}
