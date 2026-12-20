package reposettings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/yi-nology/argus/internal/severity"
)

func validateIntKnobs(s *Settings) error {
	knobs := []struct {
		name string
		ptr  *int
		lo   int
		hi   int
	}{
		{"monthly_token_budget", s.MonthlyTokenBudget, 1, maxKnobValue},
		{"task_token_budget", s.TaskTokenBudget, 1, maxKnobValue},
		{"max_diff_chars", s.MaxDiffChars, 1, maxKnobValue},
		{"comment_throttle_minutes", s.CommentThrottleMinutes, 1, maxCommentThrottleMin},
		// findings_cap 的 0 是文档化语义值（0=不封顶，FindingsCapOr 契约；
		// 与 rpolicy schema 的 0=不设限对齐）——拒 0 会让 repo 层无法把
		// 上层封顶热修回不设限（P2-3②）。负数仍拒。
		{"findings_cap", s.FindingsCap, 0, maxFindingsCap},
	}
	for _, k := range knobs {
		if k.ptr == nil {
			continue
		}
		if *k.ptr < k.lo || *k.ptr > k.hi {
			if k.lo == 0 {
				return fmt.Errorf("%s 须为 0~%d 的非负整数，得到 %d", k.name, k.hi, *k.ptr)
			}
			return fmt.Errorf("%s 须为 1~%d 的正整数，得到 %d", k.name, k.hi, *k.ptr)
		}
	}
	return nil
}

func validateTokenShape(name string, ptr *string, maxLen int) error {
	if ptr == nil {
		return nil
	}
	v := *ptr
	if v != strings.TrimSpace(v) || v == "" || len(v) > maxLen || strings.ContainsAny(v, "\t\n\r \x00") {
		return fmt.Errorf("%s 形状非法（须为非空白 ≤%d 字符单 token）: %q", name, maxLen, v)
	}
	return nil
}

func (s *Settings) validate() error {
	if err := validateIntKnobs(s); err != nil {
		return err
	}
	// severity_floor 词表校验（severity.Parse 单源：写错档位比不生效更危险）。
	if s.SeverityFloor != nil {
		if _, err := severity.Parse(*s.SeverityFloor); err != nil {
			return fmt.Errorf("severity_floor 非法: %w", err)
		}
	}
	enums := []struct {
		name  string
		ptr   *string
		vocab []string
		valid func(string) bool
	}{
		{"effort", s.Effort, EffortVocab, IsValidEffort},
		{"review_execution", s.ReviewExecution, ReviewExecutionVocab, IsValidReviewExecution},
		{"decision_ci_policy", s.DecisionCIPolicy, DecisionCIPolicyVocab, IsValidDecisionCIPolicy},
	}
	for _, e := range enums {
		if e.ptr != nil && !e.valid(*e.ptr) {
			return fmt.Errorf("%s 非法（词表 %v）: %q", e.name, e.vocab, *e.ptr)
		}
	}
	for _, tok := range []struct {
		name   string
		ptr    *string
		maxLen int
	}{
		{"review_harness", s.ReviewHarness, 64},
		{"report_template", s.ReportTemplate, 32},
		{"report_mode", s.ReportMode, 16},
	} {
		if err := validateTokenShape(tok.name, tok.ptr, tok.maxLen); err != nil {
			return err
		}
	}
	return nil
}

// Parse 解析并校验按仓配置 JSON。DisallowUnknownFields：拼写错误（如
// maxDiffChars）直接报错而不是静默无效——配置写错了比不生效更危险；
// 尾随内容一并拒绝（防手滑拼接两段 JSON 只生效第一段的误读）。
func Parse(data []byte) (*Settings, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var s Settings
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("解析 repo_settings: %w", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("repo_settings 含尾随内容（只允许单个 JSON 对象）")
	}
	if err := s.validate(); err != nil {
		return nil, err
	}
	return &s, nil
}
