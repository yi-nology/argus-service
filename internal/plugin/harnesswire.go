// harnesswire.go —— 外部 Coding Harness 的审查输出协议（V11 B3-b envelope）。
//
// 与 FindingsWire（宽容解析，面向内置模型）不同，本协议是 **fail-closed**：
// Harness 是外部进程，输出视为不可信数据；结构、词表、路径任一违规都拒绝
// 整份结果——不静默降成 low、不跳过坏条目、不把「解析不了」当成「零 findings」。
//
// 状态词表与 B1 `plugin.ExecutionStatus` **同值**（单一词表，不另造）：
// completed / partial / failed / timeout / cancelled / unsupported / uncertain。
//
// # schema: argus.harness.review/v1
//
//	{
//	  "schema_version": "argus.harness.review/v1",
//	  "status": "completed | partial | failed | timeout | cancelled | unsupported | uncertain",
//	  "summary": "一句话结论（可选）",
//	  "coverage": {
//	    "files_total": 12, "files_reviewed": 10,
//	    "files_skipped": ["a.go"], "truncated": false
//	  },
//	  "findings": [{
//	    "file": "internal/foo/bar.go", "line": 42,
//	    "severity": "critical | high | medium | low",
//	    "comment": "问题说明",
//	    "suggested_fix": "（可选）",
//	    "evidence": "file:line 引用（可选）",
//	    "evidence_snippet": "（可选）", "evidence_sha256": "（可选）",
//	    "confidence": 0.8, "chain": "（可选）"
//	  }],
//	  "missing": ["未完成的检查面"],          // partial 的缺口细节（可选）
//	  "reason": "超时/失败/拒绝/未知原因",     // 非 completed 必填
//	  "requirement_spec": { ... },            // 可选：R1 产出
//	  "compliance_report": { ... },           // 可选：R3 产出
//	  "external_session": "Harness 侧会话 ID（可选）",
//	  "usage": {"reported": true, "input_tokens": 1, "output_tokens": 2, "tool_calls": 3},
//	  "artifacts": ["产物引用（可选）"],
//	  "notes": "（可选）"
//	}
//
// # 四条硬判据
//
//  1. **status 与产物一致**：completed 不得带 missing / reason，且 coverage
//     不得有缺口（reviewed < total 或 truncated ⇒ 必须报 partial）；
//     partial 必须给出至少一个缺口信号（missing 非空或 coverage 有缺口）；
//     failed / timeout / cancelled / unsupported / uncertain 必须带 reason，
//     且不得带 findings——有部分产物就报 partial，不能既报失败又给半成品清单。
//  2. **coverage 自洽**：files_total / files_reviewed 非负、reviewed ≤ total；
//     files_skipped 必须是仓内相对路径；截断事实必须显式。
//  3. **findings 严格校验**：file 必须是仓内相对路径（无绝对路径 / `..` /
//     反斜杠 / 盘符）、line >= 0、comment 非空、severity 必须落在
//     critical/high/medium/low 词表（常见别名经 NormalizeSeverity 归一，
//     未知值拒绝）、confidence 在 [0,1]。服务端字段（by / fp / samples /
//     verified / evidence_status）**不在协议内**：Harness 试图写它们即被
//     未知字段拒绝。
//  4. **usage 不造假**：reported=false 时所有计量必须为 0；任何负数拒绝。
//
// 解析入口只接受**纯 JSON**（无 markdown 围栏、无前后缀）。适配器负责从
// Harness 原始 stdout 中剥出 JSON 再交给本协议——容错解析归适配器，
// 结构判据归这里。重复键由 encoding/json 取最后值（v1 已知边界；协议 v2
// 若引入 token 级扫描再收紧）。
package plugin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/oekit/pkg/errors"
)

// HarnessSchemaV1 外部 Harness 审查输出的当前协议版本。
const HarnessSchemaV1 = "argus.harness.review/v1"

// Harness 输出状态词表（与 B1 ExecutionStatus 同值，单一词表）。
const (
	HarnessStatusCompleted   = "completed"
	HarnessStatusPartial     = "partial"
	HarnessStatusFailed      = "failed"
	HarnessStatusTimeout     = "timeout"
	HarnessStatusCancelled   = "cancelled"
	HarnessStatusUnsupported = "unsupported"
	HarnessStatusUncertain   = "uncertain"
)

const (
	maxHarnessInputBytes = 1 << 20 // 1 MiB：整份输出上限
	maxHarnessFindings   = 1000
	maxHarnessMissing    = 64
	maxHarnessArtifacts  = 64
	maxHarnessTextBytes  = 8 << 10  // comment / summary / reason / evidence / chain
	maxHarnessFixBytes   = 32 << 10 // suggested_fix
	maxHarnessNotesBytes = 16 << 10
	maxHarnessPathBytes  = 1024
	maxHarnessSessionLen = 512
	maxHarnessSkipped    = 1000
)

// HarnessFinding Harness 在协议内可以声明的 finding 子集。
//
// 服务端字段（By/FP/Samples/Verified/EvidenceStatus）刻意不在结构里：
// 它们由 Argus 的 merger / verifier 写定，Harness 无权伪造。
type HarnessFinding struct {
	File            string  `json:"file"`
	Line            int     `json:"line"`
	Severity        string  `json:"severity"`
	Comment         string  `json:"comment"`
	SuggestedFix    string  `json:"suggested_fix,omitempty"`
	Evidence        string  `json:"evidence,omitempty"`
	EvidenceSnippet string  `json:"evidence_snippet,omitempty"`
	EvidenceSHA256  string  `json:"evidence_sha256,omitempty"`
	Confidence      float64 `json:"confidence,omitempty"`
	Chain           string  `json:"chain,omitempty"`
}

// HarnessCoverage 审查覆盖范围（对齐 B1 `plugin.Coverage` 的 wire 面）。
type HarnessCoverage struct {
	FilesTotal    int      `json:"files_total"`
	FilesReviewed int      `json:"files_reviewed"`
	FilesSkipped  []string `json:"files_skipped,omitempty"`
	Truncated     bool     `json:"truncated,omitempty"`
}

// HarnessUsage 外部用量。reported=false 表示「不知道」，不是 0。
type HarnessUsage struct {
	Reported     bool  `json:"reported"`
	InputTokens  int64 `json:"input_tokens,omitempty"`
	OutputTokens int64 `json:"output_tokens,omitempty"`
	ToolCalls    int64 `json:"tool_calls,omitempty"`
}

// HarnessOutput 一份外部 Harness 审查输出。
type HarnessOutput struct {
	SchemaVersion string           `json:"schema_version"`
	Status        string           `json:"status"`
	Summary       string           `json:"summary,omitempty"`
	Coverage      *HarnessCoverage `json:"coverage,omitempty"`
	Findings      []HarnessFinding `json:"findings,omitempty"`
	Missing       []string         `json:"missing,omitempty"`
	Reason        string           `json:"reason,omitempty"`
	// RequirementSpec / ComplianceReport 复用 Argus 既有结构（B3-b 约定）：
	// Harness 可直接返回 R1/R3 形态，缺失时由完备性门按现状判。
	RequirementSpec  *RequirementSpec  `json:"requirement_spec,omitempty"`
	ComplianceReport *ComplianceReport `json:"compliance_report,omitempty"`
	ExternalSession  string            `json:"external_session,omitempty"`
	Usage            *HarnessUsage     `json:"usage,omitempty"`
	Artifacts        []string          `json:"artifacts,omitempty"`
	Notes            string            `json:"notes,omitempty"`
}

// ParseHarnessOutput 严格解析并校验一份 Harness 输出。
//
// 返回的错误可经 errors.Is 判定为 ErrHarnessProtocol——调用方据此把
// 「协议违规」与「执行失败」分开处置（前者修 Adapter/协议，后者走重试或降级）。
func ParseHarnessOutput(raw []byte) (HarnessOutput, error) {
	if len(raw) == 0 {
		return HarnessOutput{}, errors.Wrap(ErrHarnessProtocol, "harness 协议: 输出为空")
	}
	if len(raw) > maxHarnessInputBytes {
		return HarnessOutput{}, errors.Wrapf(ErrHarnessProtocol, "harness 协议: 输出 %d 字节超过上限 %d", len(raw), maxHarnessInputBytes)
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var out HarnessOutput
	if err := dec.Decode(&out); err != nil {
		return HarnessOutput{}, errors.Wrap(ErrHarnessProtocol, "harness 协议: JSON 解析失败: "+err.Error())
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return HarnessOutput{}, errors.Wrap(ErrHarnessProtocol, "harness 协议: JSON 之后还有多余内容")
	}
	if err := out.normalizeAndValidate(); err != nil {
		return HarnessOutput{}, err
	}
	return out, nil
}

// ErrHarnessProtocol 外部 Harness 输出违反协议（结构/词表/路径/用量/覆盖）。
var ErrHarnessProtocol = errors.New("harness 协议违规")

func (o *HarnessOutput) normalizeAndValidate() error {
	o.SchemaVersion = strings.TrimSpace(o.SchemaVersion)
	if o.SchemaVersion != HarnessSchemaV1 {
		return errors.Wrapf(ErrHarnessProtocol, "harness 协议: schema_version %q 不是 %q", o.SchemaVersion, HarnessSchemaV1)
	}
	o.Status = strings.ToLower(strings.TrimSpace(o.Status))
	o.Summary = capText(strings.TrimSpace(o.Summary), maxHarnessTextBytes)
	o.Reason = capText(strings.TrimSpace(o.Reason), maxHarnessTextBytes)
	o.Notes = capText(strings.TrimSpace(o.Notes), maxHarnessNotesBytes)
	o.ExternalSession = strings.TrimSpace(o.ExternalSession)
	if len(o.ExternalSession) > maxHarnessSessionLen {
		return errors.Wrap(ErrHarnessProtocol, "harness 协议: external_session 过长")
	}
	if strings.ContainsAny(o.ExternalSession, "\x00\r\n") {
		return errors.Wrap(ErrHarnessProtocol, "harness 协议: external_session 含控制字符")
	}

	if o.Coverage != nil {
		if err := o.Coverage.normalizeAndValidate(); err != nil {
			return err
		}
	}
	if err := o.normalizeMissing(); err != nil {
		return err
	}
	if err := o.normalizeArtifacts(); err != nil {
		return err
	}
	if err := o.normalizeFindings(); err != nil {
		return err
	}
	if err := o.normalizeRequirement(); err != nil {
		return err
	}
	if err := o.normalizeCompliance(); err != nil {
		return err
	}
	if o.Usage != nil {
		if err := o.Usage.validate(); err != nil {
			return err
		}
	}
	return o.validateStatusShape()
}

func (o *HarnessOutput) validateStatusShape() error {
	switch o.Status {
	case HarnessStatusCompleted:
		if len(o.Missing) > 0 {
			return errors.Wrap(ErrHarnessProtocol, "harness 协议: completed 不得带 missing（有缺失面就报 partial）")
		}
		if o.Reason != "" {
			return errors.Wrap(ErrHarnessProtocol, "harness 协议: completed 不得带 reason（结论写在 summary）")
		}
		if gap, why := o.coverageGap(); gap {
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: coverage 有缺口（%s）却报 completed——必须报 partial", why)
		}
	case HarnessStatusPartial:
		if len(o.Missing) == 0 {
			if gap, _ := o.coverageGap(); !gap {
				return errors.Wrap(ErrHarnessProtocol, "harness 协议: partial 必须给出缺口信号（missing 非空或 coverage 有缺口）")
			}
		}
	case HarnessStatusFailed, HarnessStatusTimeout, HarnessStatusCancelled,
		HarnessStatusUnsupported, HarnessStatusUncertain:
		if o.Reason == "" {
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: %s 必须带 reason", o.Status)
		}
		if len(o.Findings) > 0 {
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: %s 不得带 findings（有部分产物就报 partial）", o.Status)
		}
		if len(o.Missing) > 0 {
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: %s 不得带 missing（missing 属于 partial）", o.Status)
		}
	default:
		return errors.Wrapf(ErrHarnessProtocol, "harness 协议: status %q 不在词表内（completed/partial/failed/timeout/cancelled/unsupported/uncertain）", o.Status)
	}
	return nil
}

// coverageGap 报告覆盖是否有缺口（reviewed < total 或 truncated）。
func (o HarnessOutput) coverageGap() (bool, string) {
	if o.Coverage == nil {
		return false, ""
	}
	if o.Coverage.Truncated {
		return true, "结果被截断"
	}
	if o.Coverage.FilesReviewed < o.Coverage.FilesTotal {
		return true, fmt.Sprintf("仅覆盖 %d/%d 文件", o.Coverage.FilesReviewed, o.Coverage.FilesTotal)
	}
	return false, ""
}

func (c *HarnessCoverage) normalizeAndValidate() error {
	if c.FilesTotal < 0 || c.FilesReviewed < 0 {
		return errors.Wrap(ErrHarnessProtocol, "harness 协议: coverage 计数不得为负")
	}
	if c.FilesReviewed > c.FilesTotal {
		return errors.Wrapf(ErrHarnessProtocol, "harness 协议: coverage reviewed %d 超过 total %d", c.FilesReviewed, c.FilesTotal)
	}
	if len(c.FilesSkipped) > maxHarnessSkipped {
		return errors.Wrapf(ErrHarnessProtocol, "harness 协议: coverage_files_skipped %d 超过上限 %d", len(c.FilesSkipped), maxHarnessSkipped)
	}
	out := make([]string, 0, len(c.FilesSkipped))
	for _, p := range c.FilesSkipped {
		p = strings.TrimSpace(p)
		if err := validateHarnessPath(p); err != nil {
			return errors.Wrapf(ErrHarnessProtocol, "harness 协议: coverage.files_skipped %s", err.Error())
		}
		out = append(out, p)
	}
	c.FilesSkipped = out
	return nil
}
