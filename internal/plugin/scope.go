// scope.go —— Argus 生成的确定性审查范围（V13.1）。
//
// 覆盖范围不能只有执行体自报的文件计数：Argus 先从 diff 生成 ReviewScope
// （基数、文件身份、必要 AC），Harness 提交实际覆盖证据，再由完备性门做
// 独立对账——自报 10/10 但范围有 100 个文件时必须失败，而不是自洽即通过。
package plugin

import (
	"encoding/json"
	"fmt"
	"strings"
)

// FileRef 审查范围内的单个文件（身份 + 变更形态）。
type FileRef struct {
	Path   string `json:"path"`
	Status string `json:"status,omitempty"` // added|modified|deleted|renamed
	Binary bool   `json:"binary,omitempty"`
}

// ReviewScope 一次审查的确定性范围（runner 从 diff/需求基线生成）。
// 空结构 = 无可用范围（此时只做 nil coverage 检查，不做基数对账）。
type ReviewScope struct {
	BaseSHA       string    `json:"base_sha,omitempty"` // PRContext 暂无 base sha，保留字段位
	HeadSHA       string    `json:"head_sha,omitempty"`
	Required      []FileRef `json:"required,omitempty"`
	Excluded      []FileRef `json:"excluded,omitempty"` // 二进制等不可行级审查的文件（仍留痕）
	RequiredACs   []string  `json:"required_acs,omitempty"`
	RequiredRules []string  `json:"required_rules,omitempty"`
}

// BuildReviewScope 从任务 diff + 需求基线生成审查范围：
//   - 非二进制变更文件 = Required（删除/重命名同样需要审查）；
//   - 二进制文件 = Excluded（无法行级审查，但显式留痕）；
//   - AC ID = RequiredACs（需求验收任务对账用）。
func BuildReviewScope(task Task) *ReviewScope {
	scope := &ReviewScope{HeadSHA: strings.TrimSpace(task.PR.HeadSHA)}
	if task.Diff != nil {
		scope.Required = make([]FileRef, 0, len(task.Diff.Files))
		for _, f := range task.Diff.Files {
			path := strings.TrimSpace(f.Path)
			if path == "" {
				continue
			}
			ref := FileRef{Path: path, Status: diffFileStatus(f), Binary: f.IsBinary}
			if f.IsBinary {
				scope.Excluded = append(scope.Excluded, ref)
				continue
			}
			scope.Required = append(scope.Required, ref)
		}
	}
	if task.Requirement != nil {
		for _, ac := range task.Requirement.ACs {
			if id := strings.TrimSpace(ac.ID); id != "" {
				scope.RequiredACs = append(scope.RequiredACs, id)
			}
		}
	}
	return scope
}

// ParseReviewScope 解析任务 artifacts 里的审查范围（非法/空返回 nil）。
func ParseReviewScope(raw string) *ReviewScope {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var scope ReviewScope
	if err := json.Unmarshal([]byte(raw), &scope); err != nil {
		return nil
	}
	return &scope
}

// RequiredPaths 返回必需文件路径（对账/展示用）。
func (s *ReviewScope) RequiredPaths() []string {
	if s == nil {
		return nil
	}
	out := make([]string, 0, len(s.Required))
	for _, f := range s.Required {
		out = append(out, f.Path)
	}
	return out
}

// VerifyCoverage 对账 Harness 自报覆盖与 Argus 生成的审查范围：
//   - files_total 必须等于范围基数（拒绝缩小分母）；
//   - files_skipped 必须是范围内文件且不重复；
//   - reviewed + skipped 必须闭合到范围基数（不允许未说明的缺口）。
//
// 返回错误即覆盖不可作为完成证明。
func (s *ReviewScope) VerifyCoverage(c *Coverage) error {
	if c == nil {
		return fmt.Errorf("未报告覆盖范围")
	}
	if c.Truncated {
		return fmt.Errorf("覆盖结果被截断，不能作为完成证明")
	}
	required := make(map[string]bool, len(s.Required))
	for _, f := range s.Required {
		required[f.Path] = true
	}
	expected := len(s.Required)
	if c.FilesTotal != expected {
		return fmt.Errorf("自报 files_total=%d 与审查范围 %d 个文件不一致", c.FilesTotal, expected)
	}
	seen := make(map[string]bool, len(c.FilesSkipped))
	for _, raw := range c.FilesSkipped {
		path := strings.TrimSpace(raw)
		if path == "" {
			continue
		}
		if !required[path] {
			return fmt.Errorf("files_skipped 含审查范围外文件 %q", path)
		}
		if seen[path] {
			return fmt.Errorf("files_skipped 重复文件 %q", path)
		}
		seen[path] = true
	}
	if c.FilesReviewed+len(seen) != expected {
		return fmt.Errorf("reviewed(%d)+skipped(%d) 与审查范围 %d 不一致（存在未说明的缺口）",
			c.FilesReviewed, len(seen), expected)
	}
	return nil
}

func diffFileStatus(f DiffFile) string {
	switch {
	case f.IsNew:
		return "added"
	case f.IsDeleted:
		return "deleted"
	case f.IsRenamed:
		return "renamed"
	default:
		return "modified"
	}
}
