// report_evidence.go —— Finding.Evidence 证据行渲染（从 report.go 拆出，
// 过 400 行结构阈值）。
package reportview

import (
	"strings"

	"github.com/oagentkit/guardx/fence"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

// evidenceLine Finding.Evidence 证据行（v6.18.0）：非空返回 indent 前缀的
// 「📎 证据：」续行（⚠️ 校验标注随之透出），空返回 ""——标准意见列表/风险链/
// 坏味组三面共用。转义与 comment 同纪律（敌对输入），换行折叠保列表结构。
// 渲染属性不入指纹，本行只读 Finding.Evidence。V12 质量治理追加 E0-E3 后缀。
func evidenceLine(f domain.Finding, indent string) string {
	ev := strings.TrimSpace(fence.EscapeUntrusted(f.Evidence))
	if ev == "" {
		return ""
	}
	ev = strings.ReplaceAll(ev, "\n", " ")
	level := plugin.EvidenceLevel(f)
	suffix := ""
	if level != "" {
		suffix = "（" + level
		if label := plugin.EvidenceLevelLabel(level); label != "" {
			suffix += " " + label
		}
		suffix += "）"
	}
	return indent + "📎 证据：" + ev + suffix + "\n"
}
