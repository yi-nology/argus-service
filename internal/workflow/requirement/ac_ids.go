package requirement

import (
	"strings"

	"github.com/yi-nology/argus/internal/plugin"
)

// ac_ids.go —— R3 checks ID 归一（真实数据校准）：线上出现 R3 输出
// ac-1/AC1/AC 1 等变体被 alignChecksToSpec 当作"发明条目"丢弃，随后
// 缺失 AC 被补齐为 unverifiable → 误触 R5.3。归一只映射回 spec 中
// 已存在的条目，真正编造的 ID（如 AC-9）仍按防线丢弃。

// canonicalACID 归一 ID：去空白/引号/反引号、转大写、AC-N 形态统一。
func canonicalACID(id string) string {
	s := strings.ToUpper(strings.TrimSpace(strings.Trim(id, "`'\"“”")))
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "：", ":")
	if strings.HasPrefix(s, "AC") {
		rest := strings.TrimLeft(strings.TrimPrefix(s, "AC"), "-_")
		if rest != "" && isDigits(rest) {
			return "AC-" + rest
		}
	}
	return s
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return len(s) > 0
}

// knownACIDs 构造归一 ID → spec 正式 ID 的映射；spec 含 AC-N 时同时接受
// 裸编号 N（模型偶发只输出编号）。
func knownACIDs(spec *plugin.RequirementSpec) map[string]string {
	known := make(map[string]string, len(spec.ACs)*2)
	for _, ac := range spec.ACs {
		canon := canonicalACID(ac.ID)
		if canon == "" {
			continue
		}
		known[canon] = ac.ID
		if strings.HasPrefix(canon, "AC-") {
			known[strings.TrimPrefix(canon, "AC-")] = ac.ID
		}
	}
	return known
}
