package plugin

import (
	"strings"

	"github.com/oekit/pkg/errors"
)

// harnesswire_fields.go —— envelope 各字段的归一与校验（与解析入口分文件，
// 单文件不越过 400 行结构阈值）。

func (o *HarnessOutput) normalizeMissing() error {
	if len(o.Missing) > maxHarnessMissing {
		return errors.Wrapf(ErrHarnessProtocol, "harness 协议: missing 条目 %d 超过上限 %d", len(o.Missing), maxHarnessMissing)
	}
	out := make([]string, 0, len(o.Missing))
	for _, item := range o.Missing {
		item = capText(strings.TrimSpace(item), maxHarnessTextBytes)
		if item == "" {
			return errors.Wrap(ErrHarnessProtocol, "harness 协议: missing 含空条目")
		}
		out = append(out, item)
	}
	o.Missing = out
	return nil
}

func (o *HarnessOutput) normalizeArtifacts() error {
	if len(o.Artifacts) > maxHarnessArtifacts {
		return errors.Wrapf(ErrHarnessProtocol, "harness 协议: artifacts 条目 %d 超过上限 %d", len(o.Artifacts), maxHarnessArtifacts)
	}
	out := make([]string, 0, len(o.Artifacts))
	for _, item := range o.Artifacts {
		item = strings.TrimSpace(item)
		if item == "" {
			return errors.Wrap(ErrHarnessProtocol, "harness 协议: artifacts 含空条目")
		}
		if len(item) > maxHarnessPathBytes {
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: artifacts 条目超过 %d 字节", maxHarnessPathBytes)
		}
		if strings.ContainsAny(item, "\x00\r\n") {
			return errors.Wrap(ErrHarnessProtocol, "harness 协议: artifacts 含控制字符")
		}
		out = append(out, item)
	}
	o.Artifacts = out
	return nil
}

func (o *HarnessOutput) normalizeFindings() error {
	if len(o.Findings) > maxHarnessFindings {
		return errors.Wrapf(ErrHarnessProtocol, "harness 协议: findings %d 条超过上限 %d", len(o.Findings), maxHarnessFindings)
	}
	for i := range o.Findings {
		f := &o.Findings[i]
		f.File = strings.TrimSpace(f.File)
		f.Comment = strings.TrimSpace(f.Comment)
		f.Severity = strings.TrimSpace(f.Severity)
		f.SuggestedFix = strings.TrimSpace(f.SuggestedFix)
		f.Evidence = strings.TrimSpace(f.Evidence)
		f.EvidenceSnippet = strings.TrimSpace(f.EvidenceSnippet)
		f.EvidenceSHA256 = strings.TrimSpace(f.EvidenceSHA256)
		f.Chain = strings.TrimSpace(f.Chain)

		if err := validateHarnessPath(f.File); err != nil {
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: findings[%d] %s", i, err.Error())
		}
		if f.Line < 0 {
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: findings[%d] line 不得为负", i)
		}
		if f.Comment == "" {
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: findings[%d] comment 为空", i)
		}
		// finding 文本是身份/证据面：超限直接拒绝，不截断（截断会改指纹与证据）。
		for _, field := range []struct {
			name  string
			value string
			limit int
		}{
			{"comment", f.Comment, maxHarnessTextBytes},
			{"suggested_fix", f.SuggestedFix, maxHarnessFixBytes},
			{"evidence", f.Evidence, maxHarnessTextBytes},
			{"evidence_snippet", f.EvidenceSnippet, maxHarnessTextBytes},
			{"evidence_sha256", f.EvidenceSHA256, maxHarnessTextBytes},
			{"chain", f.Chain, maxHarnessTextBytes},
		} {
			if len(field.value) > field.limit {
				return errors.Wrapf(ErrHarnessProtocol, "harness 协议: findings[%d] %s 超过 %d 字节", i, field.name, field.limit)
			}
		}
		sev, ok := NormalizeSeverity(f.Severity)
		if !ok {
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: findings[%d] severity %q 不在 critical/high/medium/low 词表内", i, f.Severity)
		}
		f.Severity = sev
		if f.Confidence < 0 || f.Confidence > 1 {
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: findings[%d] confidence %.2f 不在 [0,1]", i, f.Confidence)
		}
	}
	return nil
}

func (o *HarnessOutput) normalizeRequirement() error {
	if o.RequirementSpec == nil {
		return nil
	}
	seen := make(map[string]bool, len(o.RequirementSpec.ACs))
	for i, ac := range o.RequirementSpec.ACs {
		id := strings.TrimSpace(ac.ID)
		text := strings.TrimSpace(ac.Text)
		if id == "" || text == "" {
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: requirement_spec.acceptance_criteria[%d] id/text 不得为空", i)
		}
		if seen[id] {
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: requirement_spec 的 AC id %q 重复", id)
		}
		seen[id] = true
		o.RequirementSpec.ACs[i].ID = id
		o.RequirementSpec.ACs[i].Text = text
	}
	o.RequirementSpec.Source = strings.TrimSpace(o.RequirementSpec.Source)
	return nil
}

func (o *HarnessOutput) normalizeCompliance() error {
	if o.ComplianceReport == nil {
		return nil
	}
	for i, c := range o.ComplianceReport.Checks {
		status := strings.ToLower(strings.TrimSpace(c.Status))
		switch status {
		case ACImplemented, ACPartial, ACMissing, ACUnverifiable:
		default:
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: compliance_report.checks[%d] status %q 不在词表内", i, c.Status)
		}
		if strings.TrimSpace(c.ID) == "" {
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: compliance_report.checks[%d] id 为空", i)
		}
		if status == ACImplemented || status == ACPartial {
			if strings.TrimSpace(c.Evidence) == "" {
				return errors.Wrapf(ErrHarnessProtocol, "harness 协议: compliance_report.checks[%d] status=%s 必须带 evidence", i, status)
			}
		}
		o.ComplianceReport.Checks[i].Status = status
		o.ComplianceReport.Checks[i].ID = strings.TrimSpace(c.ID)
		o.ComplianceReport.Checks[i].Evidence = strings.TrimSpace(c.Evidence)
		o.ComplianceReport.Checks[i].Detail = strings.TrimSpace(c.Detail)
	}
	for i, sc := range o.ComplianceReport.ScopeCreep {
		if err := validateHarnessPath(strings.TrimSpace(sc.File)); err != nil {
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: compliance_report.scope_creep[%d] %s", i, err.Error())
		}
		o.ComplianceReport.ScopeCreep[i].File = strings.TrimSpace(sc.File)
		o.ComplianceReport.ScopeCreep[i].Note = strings.TrimSpace(sc.Note)
	}
	o.ComplianceReport.Summary = strings.TrimSpace(o.ComplianceReport.Summary)
	return nil
}

func (u HarnessUsage) validate() error {
	if u.InputTokens < 0 || u.OutputTokens < 0 || u.ToolCalls < 0 {
		return errors.Wrap(ErrHarnessProtocol, "harness 协议: usage 出现负值")
	}
	if !u.Reported && (u.InputTokens != 0 || u.OutputTokens != 0 || u.ToolCalls != 0) {
		return errors.Wrap(ErrHarnessProtocol, "harness 协议: reported=false 时用量必须全零（不知道不是 0）")
	}
	return nil
}
