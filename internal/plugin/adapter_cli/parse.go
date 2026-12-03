// parse.go —— OCR（alibaba/open-code-review v1.12+/v1.14.8）与通用 CLI JSON 输出解析。
// 同时支持 OCR 最新 jsonOutput（status/summary.total_tokens/warnings/comments[]，单条
// 字段 path/content/start_line/end_line/severity/suggestion_code）与历史/通用 CLI
// 变体（裸数组、findings/issues/data.comments、file/line/comment/level/suggested_fix）。
package adapter_cli

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/oagentkit/textx/reportutil"

	"github.com/yi-nology/argus/internal/domain"
)

// ocrStatusFailed 外部 OCR CLI JSON 输出的失败状态取值（上游 jsonOutput.Status，与 storage 无关）。
const ocrStatusFailed = "failed"

// ParseFindings 解析 CLI JSON 输出为归一化 Findings（保持向后兼容）。
func ParseFindings(stdout string) ([]domain.Finding, error) {
	findings, _, err := ParseOutput(stdout)
	return findings, err
}

// ParseOutput 解析 CLI JSON 输出，返回归一化 Findings 与可选总 Token 消费量。
// 当 OCR 输出显式声明 status=="failed"，或零意见且含 subtask_error warning 时，
// 返回 error 交由 Merger 标注降级，避免把执行失败误判为「零问题通过」。
func ParseOutput(stdout string) ([]domain.Finding, int, error) {
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" {
		return nil, 0, fmt.Errorf("cli 无输出")
	}
	items, meta, err := extractOutput(trimmed)
	if err != nil {
		return nil, 0, err
	}
	if strings.EqualFold(meta.status, ocrStatusFailed) {
		msg := strings.TrimSpace(meta.message)
		if msg == "" {
			msg = "OCR 审查返回 failed 状态"
		}
		return nil, meta.tokensUsed, fmt.Errorf("cli 审查失败: %s", msg)
	}
	var out []domain.Finding
	for _, it := range items {
		obj, ok := it.(map[string]any)
		if !ok {
			continue
		}
		file := firstString(obj, "path", "Path", "file", "File", "filename", "Filename")
		if file == "" {
			continue
		}
		line := parseLine(obj)
		// OCR v1.12+（model.LlmComment）正文键为 content；兼容旧/通用变体。
		comment := firstString(obj, "content", "Content", "comment", "Comment", "message", "Message", "body", "Body", "description", "Description")
		if comment == "" {
			continue
		}
		rawSev := firstString(obj, "severity", "Severity", "level", "Level", "priority", "Priority")
		sev, ok := reportutil.Normalize(rawSev)
		if !ok {
			sev = reportutil.Low // 越界归 low（Merger 亦会兜底告警）
		}
		// OCR v1.12+ 建议代码键为 suggestion_code；兼容旧/通用变体。
		suggestedFix := firstString(obj, "suggestion_code", "SuggestionCode", "suggested_fix", "SuggestedFix", "suggestedFix", "fix", "Fix")
		evidence := firstString(obj, "evidence", "Evidence")
		snippet := firstString(obj, "evidence_snippet", "EvidenceSnippet")
		out = append(out, domain.Finding{
			File:            file,
			Line:            line,
			Severity:        sev,
			Comment:         comment,
			SuggestedFix:    suggestedFix,
			Evidence:        evidence,
			EvidenceSnippet: snippet,
		})
	}
	if len(out) == 0 {
		if len(items) == 0 {
			if meta.hasSubtaskError {
				msg := strings.TrimSpace(meta.message)
				if msg == "" {
					msg = "OCR 子任务执行失败导致零有效结果"
				}
				return nil, meta.tokensUsed, fmt.Errorf("cli 审查未完成: %s", msg)
			}
			// 合法的"零意见"输出（干净 PR 的 [] / {"comments":[]} / {"comments":null}）。
			return nil, meta.tokensUsed, nil
		}
		return nil, meta.tokensUsed, fmt.Errorf("cli JSON 中未解析出任何 finding（输出前 200 字节: %.200s）", trimmed)
	}
	return out, meta.tokensUsed, nil
}

type outputMeta struct {
	status          string
	message         string
	tokensUsed      int
	hasSubtaskError bool
}

// extractOutput 支持裸数组 [...] 与对象包装 {"comments":[...], "summary":..., "status":...} 等。
func extractOutput(s string) ([]any, outputMeta, error) {
	var raw []any
	if err := json.Unmarshal([]byte(s), &raw); err == nil {
		return raw, outputMeta{}, nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(s), &obj); err != nil {
		// OCR v1.14+ 在 partial 退出时会向 stdout 连续输出两个 JSON 对象
		// （首段 status="partial" 含已完成分组的 comments，尾段 status="failed" 收口）：
		// 退化到 json.Decoder 流式读取，优先选取含非空意见数组的对象。
		obj = decodePreferredObject(s)
		if obj == nil {
			return nil, outputMeta{}, fmt.Errorf("输出不是合法 JSON: %w", err)
		}
	}
	meta := parseOutputMeta(obj)
	for _, key := range []string{"comments", "findings", "issues", "data", "result", "results"} {
		v, ok := obj[key]
		if !ok {
			continue
		}
		if v == nil && (key == "comments" || key == "findings" || key == "issues") {
			// Go 侧 nil slice 序列化为 {"comments": null} 视为合法空数组
			return []any{}, meta, nil
		}
		switch t := v.(type) {
		case []any:
			return t, meta, nil
		case map[string]any:
			for _, k2 := range []string{"comments", "findings", "issues", "items"} {
				if v2, exists := t[k2]; exists {
					if v2 == nil {
						return []any{}, meta, nil
					}
					if arr, ok := v2.([]any); ok {
						return arr, meta, nil
					}
				}
			}
		}
	}
	if strings.EqualFold(meta.status, ocrStatusFailed) {
		return nil, meta, nil
	}
	return nil, meta, fmt.Errorf("JSON 中未找到 comments/findings 数组")
}

// decodePreferredObject 从拼接的多段 JSON 对象流中挑选最优结果对象：
// 1) 优先返回含非空 comments/findings 数组且非 failed 的对象；
// 2) 若各段均无有效意见但存在 failed 段，返回 failed 段以免误判为空结果通过；
// 3) 否则回退首个对象。
func decodePreferredObject(s string) map[string]any {
	dec := json.NewDecoder(strings.NewReader(s))
	var first, failedObj map[string]any
	for {
		var obj map[string]any
		if err := dec.Decode(&obj); err != nil {
			break
		}
		if first == nil {
			first = obj
		}
		meta := parseOutputMeta(obj)
		if strings.EqualFold(meta.status, ocrStatusFailed) {
			if failedObj == nil {
				failedObj = obj
			}
			continue
		}
		if hasNonEmptyComments(obj) {
			return obj
		}
	}
	if failedObj != nil {
		return failedObj
	}
	return first
}

func hasNonEmptyComments(obj map[string]any) bool {
	for _, key := range []string{"comments", "findings", "issues"} {
		if arr, ok := obj[key].([]any); ok && len(arr) > 0 {
			return true
		}
	}
	return false
}

func parseOutputMeta(obj map[string]any) outputMeta {
	meta := outputMeta{
		status:  firstString(obj, "status", "review_status"),
		message: firstString(obj, "message"),
	}
	if sum, ok := obj["summary"].(map[string]any); ok {
		tot := firstInt(sum, "total_tokens", "totalTokens")
		if tot <= 0 {
			tot = firstInt(sum, "input_tokens", "inputTokens") + firstInt(sum, "output_tokens", "outputTokens")
		}
		if tot > 0 {
			meta.tokensUsed = tot
		}
	}
	if warns, ok := obj["warnings"].([]any); ok {
		for _, w := range warns {
			wm, ok := w.(map[string]any)
			if !ok {
				continue
			}
			wt := firstString(wm, "type", "Type")
			if wt == "subtask_error" || wt == "scan_subtask_error" {
				meta.hasSubtaskError = true
				if meta.message == "" {
					meta.message = firstString(wm, "message", "Message")
				}
			}
		}
	}
	return meta
}

func parseLine(obj map[string]any) int {
	for _, k := range []string{"start_line", "StartLine", "line", "Line", "line_number", "Line_number", "end_line", "EndLine"} {
		if n := firstInt(obj, k); n > 0 {
			return n
		}
	}
	return 0
}

func firstInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch t := v.(type) {
		case float64:
			return int(t)
		case int:
			return t
		case int64:
			return int(t)
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
				return n
			}
		}
	}
	return 0
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch t := v.(type) {
			case string:
				if s := strings.TrimSpace(t); s != "" {
					return s
				}
			case float64:
				return strconv.Itoa(int(t))
			}
		}
	}
	return ""
}
