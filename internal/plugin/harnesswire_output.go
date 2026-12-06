package plugin

import (
	"fmt"
	"strings"

	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/argus/internal/domain"
)

// harnesswire_output.go —— 协议输出的映射与展示面（Finding 映射 / 降级注记 /
// 路径与截断工具）。判据本体在 harnesswire.go 与 harnesswire_fields.go。

// DomainFindings 把协议 findings 映射成 Argus 内部 Finding（By 由调用方给）。
//
// 只搬运协议内字段；FP/Samples/Verified/EvidenceStatus 保持零值，
// 由 merger / verifier 在后续步骤写定。
func (o HarnessOutput) DomainFindings(by string) []domain.Finding {
	out := make([]domain.Finding, 0, len(o.Findings))
	for _, f := range o.Findings {
		out = append(out, domain.Finding{
			File:            f.File,
			Line:            f.Line,
			Severity:        f.Severity,
			Comment:         f.Comment,
			By:              by,
			SuggestedFix:    f.SuggestedFix,
			Evidence:        f.Evidence,
			EvidenceSnippet: f.EvidenceSnippet,
			EvidenceSHA256:  f.EvidenceSHA256,
			Confidence:      f.Confidence,
			Chain:           f.Chain,
		})
	}
	return out
}

// DegradedNote 返回应写进 Result.Notes 的降级说明；completed 返回空。
//
// 复用既有 DegradationMarker，merger 会把它透出为报告顶部降级注记——
// 不能让 partial / timeout / cancelled / failed / unsupported / uncertain
// 看起来像一次正常完成。
func (o HarnessOutput) DegradedNote() string {
	switch o.Status {
	case HarnessStatusPartial:
		if len(o.Missing) > 0 {
			return DegradationMarker + " harness partial：缺 " + strings.Join(o.Missing, "、")
		}
		return DegradationMarker + " harness partial：" + o.coverageReason()
	case HarnessStatusFailed, HarnessStatusTimeout, HarnessStatusCancelled,
		HarnessStatusUnsupported, HarnessStatusUncertain:
		return DegradationMarker + " harness " + o.Status + "：" + o.Reason
	default:
		return ""
	}
}

func (o HarnessOutput) coverageReason() string {
	if gap, why := o.coverageGap(); gap {
		return why
	}
	return "覆盖不完整"
}

func validateHarnessPath(p string) error {
	if p == "" {
		return errors.New("file 为空")
	}
	if len(p) > maxHarnessPathBytes {
		return fmt.Errorf("file 超过 %d 字节", maxHarnessPathBytes)
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\") {
		return fmt.Errorf("file %q 不得是绝对路径", p)
	}
	if strings.ContainsAny(p, "\x00\r\n") {
		return fmt.Errorf("file %q 含控制字符", p)
	}
	if strings.Contains(p, "\\") {
		return fmt.Errorf("file %q 必须用 / 分隔", p)
	}
	if strings.Contains(p, ":") {
		return fmt.Errorf("file %q 不得含盘符/冒号", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" {
			return fmt.Errorf("file %q 含空路径段", p)
		}
		if seg == "." || seg == ".." {
			return fmt.Errorf("file %q 含 . / .. 路径段", p)
		}
	}
	return nil
}

// capText 按字节上限截断（保留 UTF-8 边界），超限时补省略号。
func capText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8Boundary(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// utf8Boundary 判断 b 是否是 UTF-8 字符的起始字节。
func utf8Boundary(b byte) bool { return b&0xC0 != 0x80 }
