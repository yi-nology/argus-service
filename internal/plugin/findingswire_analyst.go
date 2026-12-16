// findingswire_analyst.go —— 深度报告综合段扩展产物（#210/#211/#212）：
// 按类变更总结 / 七维影响面语义矩阵 / 风险分级 / 已核段，以及旧 JSON 零值
// 兼容的敌对输入钳制。全部纯函数（无 IO），由 SanitizeAnalyst 统一调用。

package plugin

import "strings"

// ChangeSummary 按类归纳的变更总结（#210：MR 描述空洞分支产出）。
type ChangeSummary struct {
	Features     []string `json:"features,omitempty"`
	Fixes        []string `json:"fixes,omitempty"`
	Refactors    []string `json:"refactors,omitempty"`
	ConfigCI     []string `json:"config_ci,omitempty"`
	Dependencies []string `json:"dependencies,omitempty"`
	DataProtocol []string `json:"data_protocol,omitempty"`
	Tests        []string `json:"tests,omitempty"`
}

// Empty 是否没有任何分类内容（N=0 省略判据）。
func (s *ChangeSummary) Empty() bool {
	if s == nil {
		return true
	}
	return len(s.Features) == 0 && len(s.Fixes) == 0 && len(s.Refactors) == 0 &&
		len(s.ConfigCI) == 0 && len(s.Dependencies) == 0 && len(s.DataProtocol) == 0 &&
		len(s.Tests) == 0
}

// ImpactMatrix 影响面七维语义矩阵（#210）：每维结论 + 证据。
type ImpactMatrix struct {
	Callers       string `json:"callers,omitempty"`
	Contract      string `json:"contract,omitempty"`
	Data          string `json:"data,omitempty"`
	Runtime       string `json:"runtime,omitempty"`
	Deploy        string `json:"deploy,omitempty"`
	Observability string `json:"observability,omitempty"`
	Tests         string `json:"tests,omitempty"`
}

// Empty 是否七维全空（有内容才渲染）。
func (m *ImpactMatrix) Empty() bool {
	if m == nil {
		return true
	}
	for _, v := range []string{m.Callers, m.Contract, m.Data, m.Runtime, m.Deploy, m.Observability, m.Tests} {
		if strings.TrimSpace(v) != "" {
			return false
		}
	}
	return true
}

// RiskGrade 设计风险分级条目（#210：高/中/低 + 证据说明）。
type RiskGrade struct {
	Level string `json:"level"`
	Note  string `json:"note"`
}

// CheckedSection 「已核」段（#212）：四类结论 + 已有讨论处置，空段整节删。
type CheckedSection struct {
	Callers     string `json:"callers,omitempty"`
	Boundary    string `json:"boundary,omitempty"`
	Compat      string `json:"compat,omitempty"`
	Tests       string `json:"tests,omitempty"`
	Discussions string `json:"discussions,omitempty"`
}

// Empty 是否五格全空。
func (c *CheckedSection) Empty() bool {
	if c == nil {
		return true
	}
	for _, v := range []string{c.Callers, c.Boundary, c.Compat, c.Tests, c.Discussions} {
		if strings.TrimSpace(v) != "" {
			return false
		}
	}
	return true
}

// IsEmpty 综合段产物是否全空（降级判据：模型对空洞输入返回零值段）。
func (sec *AnalystSections) IsEmpty() bool {
	if sec == nil {
		return true
	}
	return len(sec.Claims) == 0 && len(sec.TestGaps) == 0 && len(sec.OpenQuestions) == 0 &&
		(sec.Design == nil || sec.Design.IsEmpty()) && sec.Summary.Empty() &&
		sec.Impact.Empty() && len(sec.RiskGrades) == 0 && sec.Checked.Empty()
}

// IsEmpty 结构维度是否毫无内容（未触发且无子列表无首步无迁移）。
func (d *Design) IsEmpty() bool {
	if d == nil {
		return true
	}
	return !d.Triggered && len(d.ObjectGraph) == 0 && len(d.Cohesion) == 0 &&
		len(d.Coupling) == 0 && strings.TrimSpace(d.Migration) == "" &&
		strings.TrimSpace(d.FirstMove) == "" && !d.KeepAsIs && !d.Blocking
}

func sanitizeChangeSummary(s *ChangeSummary) *ChangeSummary {
	if s == nil {
		return nil
	}
	out := &ChangeSummary{
		Features:     clampStrList(s.Features),
		Fixes:        clampStrList(s.Fixes),
		Refactors:    clampStrList(s.Refactors),
		ConfigCI:     clampStrList(s.ConfigCI),
		Dependencies: clampStrList(s.Dependencies),
		DataProtocol: clampStrList(s.DataProtocol),
		Tests:        clampStrList(s.Tests),
	}
	if out.Empty() {
		return nil
	}
	return out
}

func clampOptText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return truncItem(s)
}

func sanitizeImpactMatrix(m *ImpactMatrix) *ImpactMatrix {
	if m == nil {
		return nil
	}
	out := &ImpactMatrix{
		Callers:       clampOptText(m.Callers),
		Contract:      clampOptText(m.Contract),
		Data:          clampOptText(m.Data),
		Runtime:       clampOptText(m.Runtime),
		Deploy:        clampOptText(m.Deploy),
		Observability: clampOptText(m.Observability),
		Tests:         clampOptText(m.Tests),
	}
	if out.Empty() {
		return nil
	}
	return out
}

func sanitizeRiskGrades(in []RiskGrade) []RiskGrade {
	if len(in) == 0 {
		return nil
	}
	const maxGrades = 10
	out := make([]RiskGrade, 0, min(len(in), maxGrades))
	for _, g := range in {
		level := strings.TrimSpace(g.Level)
		note := clampOptText(g.Note)
		if level == "" && note == "" {
			continue
		}
		out = append(out, RiskGrade{Level: truncItem(level), Note: note})
		if len(out) >= maxGrades {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeCheckedSection(c *CheckedSection) *CheckedSection {
	if c == nil {
		return nil
	}
	out := &CheckedSection{
		Callers:     clampOptText(c.Callers),
		Boundary:    clampOptText(c.Boundary),
		Compat:      clampOptText(c.Compat),
		Tests:       clampOptText(c.Tests),
		Discussions: clampOptText(c.Discussions),
	}
	if out.Empty() {
		return nil
	}
	return out
}
